package steps

import (
	"context"
	"time"

	"github.com/imfact-labs/currency-model/app/runtime/contracts"
	"github.com/imfact-labs/currency-model/operation/extras"
	"github.com/imfact-labs/mitum2/launch"
	"github.com/pkg/errors"

	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/isaac"
	isaacdatabase "github.com/imfact-labs/mitum2/isaac/database"
	isaacoperation "github.com/imfact-labs/mitum2/isaac/operation"
	"github.com/imfact-labs/mitum2/util"
	"github.com/imfact-labs/mitum2/util/localtime"
	"github.com/imfact-labs/mitum2/util/logging"
)

func PProposalMaker(pctx context.Context) (context.Context, error) {
	e := util.StringError("prepare proposal maker")

	var log *logging.Logging
	var local base.LocalNode
	var isaacparams *isaac.Params
	var pool *isaacdatabase.TempPool
	var db isaac.Database

	if err := util.LoadFromContextOK(pctx,
		launch.LoggingContextKey, &log,
		launch.LocalContextKey, &local,
		launch.ISAACParamsContextKey, &isaacparams,
		launch.PoolDatabaseContextKey, &pool,
		launch.CenterDatabaseContextKey, &db,
	); err != nil {
		return pctx, e.Wrap(err)
	}

	opf, err := proposalMakderGetOperationsFunc(pctx)
	if err != nil {
		return pctx, e.Wrap(err)
	}

	pm := isaac.NewProposalMaker(
		local,
		isaacparams.NetworkID(),
		opf,
		pool,
		db.LastBlockMap,
	)

	_ = pm.SetLogging(log)

	return context.WithValue(pctx, launch.ProposalMakerContextKey, pm), nil
}

func proposalMakderGetOperationsFunc(pctx context.Context) (
	func(context.Context, base.Height) ([][2]util.Hash, error),
	error,
) {
	var log *logging.Logging
	var local base.LocalNode
	var params *launch.LocalParams
	var db isaac.Database
	var pool *isaacdatabase.TempPool
	var f contracts.ProposalOperationFactHintFunc

	if err := util.LoadFromContextOK(pctx,
		launch.LoggingContextKey, &log,
		launch.LocalContextKey, &local,
		launch.LocalParamsContextKey, &params,
		launch.CenterDatabaseContextKey, &db,
		launch.PoolDatabaseContextKey, &pool,
		contracts.ProposalOperationFactHintContextKey, &f,
	); err != nil {
		return nil, err
	}

	operationfilterf := f()

	return func(ctx context.Context, height base.Height) ([][2]util.Hash, error) {
		policy := db.LastNetworkPolicy()
		if policy == nil {
			return nil, nil
		}

		n := policy.MaxOperationsInProposal()
		if n < 1 {
			return nil, nil
		}

		hs, err := pool.OperationHashesWithSelectionFilter(
			ctx,
			height,
			n,

			// false: pool 후보에서 제거한다.
			func(meta isaac.PoolOperationRecordMeta) (bool, error) {
				if !operationfilterf(meta.Hint()) {
					return false, errors.Errorf("not supported operation")
				}

				switch found, err := db.ExistsKnownOperation(meta.Operation()); {
				case err != nil:
					return false, err
				case found:
					log.Log().Trace().
						Stringer("operation", meta.Operation()).
						Msg("already processed; known operation")

					return false, nil
				}

				switch found, err := db.ExistsInStateOperation(meta.Fact()); {
				case err != nil:
					return false, err
				case found:
					log.Log().Trace().
						Stringer("operation", meta.Fact()).
						Msg("already processed; in state")

					return false, nil
				}

				var expire time.Duration

				switch ht := meta.Hint(); {
				case ht.Type() == isaacoperation.SuffrageCandidateFactHint.Type(),
					ht.Type() == isaacoperation.SuffrageJoinFactHint.Type():
					expire = params.MISC.ValidProposalSuffrageOperationsExpire()
				default:
					expire = params.MISC.ValidProposalOperationExpire()
				}

				if localtime.Now().UTC().After(meta.AddedAt().Add(expire)) {
					return false, nil
				}

				return true, nil
			},

			// false: 이번 proposal에서만 보류하고 pool에는 유지한다.
			newProposalSelectionFilter(ctx, pool, log),
		)
		if err != nil {
			return nil, err
		}

		return hs, nil
	}, nil
}

func newProposalSelectionFilter(
	ctx context.Context,
	pool *isaacdatabase.TempPool,
	log *logging.Logging,
) func(isaac.PoolOperationRecordMeta) (bool, error) {
	selected := make(map[string]struct{})

	return func(meta isaac.PoolOperationRecordMeta) (bool, error) {
		op, found, err := pool.Operation(ctx, meta.Operation())
		switch {
		case err != nil:
			return false, err
		case !found:
			return false, errors.Errorf(
				"operation not found in pool, %q",
				meta.Operation(),
			)
		}

		keys, err := extras.OperationDuplicationKeys(op)
		if err != nil {
			return false, err
		}

		for key := range keys {
			if _, found := selected[key]; found {
				log.Log().Trace().
					Stringer("operation", meta.Operation()).
					Str("duplication_key", key).
					Msg("operation deferred because its DeDupeKey is already selected")

				return false, nil
			}
		}

		for key := range keys {
			selected[key] = struct{}{}
		}

		return true, nil
	}
}
