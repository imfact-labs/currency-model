package steps

import (
	"context"
	"testing"

	"github.com/imfact-labs/currency-model/common"
	"github.com/imfact-labs/currency-model/operation/currency"
	operationtest "github.com/imfact-labs/currency-model/operation/test"
	"github.com/imfact-labs/currency-model/types"
	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/isaac"
	isaacdatabase "github.com/imfact-labs/mitum2/isaac/database"
	leveldbstorage "github.com/imfact-labs/mitum2/storage/leveldb"
	"github.com/imfact-labs/mitum2/util"
	"github.com/imfact-labs/mitum2/util/encoder"
	jsonenc "github.com/imfact-labs/mitum2/util/encoder/json"
	"github.com/imfact-labs/mitum2/util/logging"
	"github.com/rs/zerolog"
)

func TestProposalSelectionDefersCrossHintDuplicateAndRetriesAfterCommit(
	t *testing.T,
) {
	ctx := context.Background()

	// TempPool이 Transfer/CreateAccount operation을 encode/decode할 수 있도록
	// currency model의 hinter를 등록한다.
	jenc := jsonenc.NewEncoder()
	encs := encoder.NewEncoders(jenc, jenc)

	if err := LoadHinters(encs); err != nil {
		t.Fatalf("load hinters: %v", err)
	}

	pool, err := isaacdatabase.NewTempPool(
		leveldbstorage.NewMemStorage(),
		encs,
		jenc,
		0,
	)
	if err != nil {
		t.Fatalf("new temp pool: %v", err)
	}
	defer pool.Close()

	log := logging.NewLogging(func(c zerolog.Context) zerolog.Context {
		return c.Str("module", "proposal-selection-filter-test")
	})

	getter := operationtest.NewMockStateGetter()

	var tp operationtest.TestProcessor
	tp.Setup(getter)

	senderSeed := tp.NewPrivateKey("sender")
	sender, _, senderPrivateKey := tp.NewTestAccountState(senderSeed, true)

	receiverSeed := tp.NewPrivateKey("receiver")
	receiver, _, _ := tp.NewTestAccountState(receiverSeed, true)

	newAccountSeed := tp.NewPrivateKey("new-account")
	_, newAccountKeys, _ := tp.NewTestAccountState(newAccountSeed, true)

	amount := types.NewAmount(common.NewBig(1), tp.GenesisCurrency)

	// Transfer와 CreateAccount는 서로 다른 operation hint를 사용한다.
	transfer, err := currency.NewTransfer(currency.NewTransferFact(
		[]byte("transfer"),
		sender,
		[]currency.TransferItem{
			currency.NewTransferItemMultiAmounts(
				receiver,
				[]types.Amount{amount},
			),
		},
		tp.GenesisCurrency,
	))
	if err != nil {
		t.Fatalf("new transfer: %v", err)
	}

	if err := transfer.Sign(senderPrivateKey, tp.NetworkID); err != nil {
		t.Fatalf("sign transfer: %v", err)
	}

	createAccount, err := currency.NewCreateAccount(
		currency.NewCreateAccountFact(
			[]byte("create-account"),
			sender,
			[]currency.CreateAccountItem{
				currency.NewCreateAccountItemMultiAmounts(
					newAccountKeys,
					[]types.Amount{amount},
				),
			},
			tp.GenesisCurrency,
		),
	)
	if err != nil {
		t.Fatalf("new create account: %v", err)
	}

	if err := createAccount.Sign(senderPrivateKey, tp.NetworkID); err != nil {
		t.Fatalf("sign create account: %v", err)
	}

	if transfer.Hint().String() == createAccount.Hint().String() {
		t.Fatal("test setup requires different operation hints")
	}

	for _, op := range []base.Operation{transfer, createAccount} {
		added, err := pool.SetOperation(ctx, op)
		if err != nil {
			t.Fatalf("set operation %q: %v", op.Hash(), err)
		}
		if !added {
			t.Fatalf("operation %q was not added to pool", op.Hash())
		}
	}

	containsHash := func(
		hashes [][2]util.Hash,
		target util.Hash,
	) bool {
		for i := range hashes {
			if hashes[i][0].Equal(target) {
				return true
			}
		}

		return false
	}

	height := base.Height(33)

	// proposal #1:
	// 동일 sender/currency DeDupeKey를 가진 두 operation 중 하나만 선택된다.
	firstSelection, err := pool.OperationHashesWithSelectionFilter(
		ctx,
		height,
		2,
		nil,
		newProposalSelectionFilter(ctx, pool, log),
	)
	if err != nil {
		t.Fatalf("first selection: %v", err)
	}

	if len(firstSelection) != 1 {
		t.Fatalf(
			"expected exactly one cross-hint operation in first proposal, got %d",
			len(firstSelection),
		)
	}

	selectedHash := firstSelection[0][0]

	var deferred base.Operation

	switch {
	case selectedHash.Equal(transfer.Hash()):
		deferred = createAccount
	case selectedHash.Equal(createAccount.Hash()):
		deferred = transfer
	default:
		t.Fatalf("unexpected selected operation %q", selectedHash)
	}

	// deferred operation의 body가 pool에 남아 있어야 한다.
	if _, found, err := pool.Operation(ctx, deferred.Hash()); err != nil {
		t.Fatalf("find deferred operation: %v", err)
	} else if !found {
		t.Fatalf(
			"deferred operation %q must remain in the pool",
			deferred.Hash(),
		)
	}

	// proposal #2:
	// proposal #1의 selected operation이 committed되어 known이 되었다고 가정한다.
	// 실제 proposal maker의 db.ExistsKnownOperation(meta.Operation()) 조건과
	// 같은 의미로 selected operation만 candidate queue에서 제거한다.
	removeCommitted := func(
		meta isaac.PoolOperationRecordMeta,
	) (bool, error) {
		return !meta.Operation().Equal(selectedHash), nil
	}

	secondSelection, err := pool.OperationHashesWithSelectionFilter(
		ctx,
		height+1,
		2,
		removeCommitted,
		newProposalSelectionFilter(ctx, pool, log),
	)
	if err != nil {
		t.Fatalf("second selection: %v", err)
	}

	if len(secondSelection) != 1 {
		t.Fatalf(
			"expected deferred operation to be selected in next proposal, got %d",
			len(secondSelection),
		)
	}

	if !secondSelection[0][0].Equal(deferred.Hash()) {
		t.Fatalf(
			"expected deferred operation %q, got %q",
			deferred.Hash(),
			secondSelection[0][0],
		)
	}

	// committed operation은 candidate queue에서 제거되고,
	// deferred operation은 다음에도 candidate로 남아 있다.
	remaining, err := pool.OperationHashes(
		ctx,
		height+2,
		2,
		nil,
	)
	if err != nil {
		t.Fatalf("find remaining candidates: %v", err)
	}

	if containsHash(remaining, selectedHash) {
		t.Fatalf(
			"committed operation %q must not remain a candidate",
			selectedHash,
		)
	}

	if !containsHash(remaining, deferred.Hash()) {
		t.Fatalf(
			"deferred operation %q must remain a candidate",
			deferred.Hash(),
		)
	}
}
