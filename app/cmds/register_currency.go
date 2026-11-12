package cmds

import (
	"context"

	"github.com/imfact-labs/currency-model/operation/currency"
	"github.com/imfact-labs/currency-model/types"
	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/util"
	"github.com/pkg/errors"
)

type CurrencyFixedFeeerFlags struct {
	Receiver AddressFlag `name:"receiver" help:"fee receiver account address"`
	Amount   BigFlag     `name:"amount" help:"fee amount"`
	feeer    types.Feeer
}

func (fl *CurrencyFixedFeeerFlags) IsValid([]byte) error {
	if len(fl.Receiver.String()) < 1 {
		return nil
	}

	var receiver base.Address
	if a, err := fl.Receiver.Encode(enc); err != nil {
		return util.ErrInvalid.Errorf("Invalid receiver format, %v: %v", fl.Receiver.String(), err)
	} else if err := a.IsValid(nil); err != nil {
		return util.ErrInvalid.Errorf("Invalid receiver address, %v: %v", fl.Receiver.String(), err)
	} else {
		receiver = a
	}

	fl.feeer = types.NewFixedFeeer(receiver, fl.Amount.Big)
	return fl.feeer.IsValid(nil)
}

type CurrencyFixedItemDataSizeExecutionFeeerFlags struct {
	Receiver        AddressFlag `name:"receiver" help:"fee receiver account address"`
	BaseAmount      BigFlag     `name:"base-amount" help:"fee amount"`
	ItemAmount      BigFlag     `name:"item-amount" help:"item fee amount"`
	DataSizeAmount  BigFlag     `name:"data-size-amount" help:"data size fee amount"`
	DataSizeUnit    int64       `name:"data-size-unit" help:"data size unit"`
	ExecutionAmount BigFlag     `name:"execution-amount" help:"execution fee amount"`
	feeer           types.Feeer
}

func (fl *CurrencyFixedItemDataSizeExecutionFeeerFlags) IsValid([]byte) error {
	if len(fl.Receiver.String()) < 1 {
		return nil
	}

	var receiver base.Address
	if a, err := fl.Receiver.Encode(enc); err != nil {
		return util.ErrInvalid.Errorf("Invalid receiver format, %v: %v", fl.Receiver.String(), err)
	} else if err := a.IsValid(nil); err != nil {
		return util.ErrInvalid.Errorf("Invalid receiver address, %v: %v", fl.Receiver.String(), err)
	} else {
		receiver = a
	}

	fl.feeer = types.NewFixedItemDataSizeExecutionFeeer(
		receiver, fl.BaseAmount.Big, fl.ItemAmount.Big, fl.DataSizeAmount.Big, fl.DataSizeUnit, fl.ExecutionAmount.Big)
	return fl.feeer.IsValid(nil)
}

type CurrencyPolicyFlags struct {
	NewAccountMinBalance BigFlag `name:"new-account-min-balance" help:"minimum balance for new account"` // nolint lll
}

func (*CurrencyPolicyFlags) IsValid([]byte) error {
	return nil
}

type CurrencyDesignFlags struct {
	Currency                                     CurrencyIDFlag `arg:"" name:"currency-id" help:"currency id" required:"true"`
	GenesisAmount                                BigFlag        `arg:"" name:"genesis-amount" help:"genesis amount" required:"true"`
	Decimal                                      BigFlag        `arg:"" name:"decimal" help:"decimal" required:"true"`
	GenesisAccount                               AddressFlag    `arg:"" name:"genesis-account" help:"genesis-account address for genesis balance" required:"true"` // nolint lll
	CurrencyPolicyFlags                          `prefix:"policy-" help:"currency policy" required:"true"`
	FeeerString                                  string `name:"feeer" help:"feeer type, {nil, fixed, fixed-item-data-size-execution}" required:"true"`
	CurrencyFixedFeeerFlags                      `prefix:"feeer-fixed-" help:"fixed feeer"`
	CurrencyFixedItemDataSizeExecutionFeeerFlags `prefix:"feeer-fixed-item-data-size-execution-" help:"fixed item data size execution feeer"`
	currencyDesign                               types.CurrencyDesign
}

func (fl *CurrencyDesignFlags) IsValid([]byte) error {
	if err := fl.CurrencyPolicyFlags.IsValid(nil); err != nil {
		return err
	}

	var feeer types.Feeer
	switch t := fl.FeeerString; t {
	case types.FeeerNil, "":
		feeer = types.NewNilFeeer()
	case types.FeeerFixed:
		if err := fl.CurrencyFixedFeeerFlags.IsValid(nil); err != nil {
			return err
		}
		feeer = fl.CurrencyFixedFeeerFlags.feeer
	case types.FeeerFixedItemDataSizeExecution:
		if err := fl.CurrencyFixedItemDataSizeExecutionFeeerFlags.IsValid(nil); err != nil {
			return err
		}
		feeer = fl.CurrencyFixedItemDataSizeExecutionFeeerFlags.feeer
	default:
		return util.ErrInvalid.Errorf("Unknown feeer type, %v", t)
	}

	if feeer == nil {
		return util.ErrInvalid.Errorf("Empty feeer flags")
	} else if err := feeer.IsValid(nil); err != nil {
		return err
	}

	po := types.NewCurrencyPolicy(fl.CurrencyPolicyFlags.NewAccountMinBalance.Big, feeer)
	if err := po.IsValid(nil); err != nil {
		return err
	}

	var genesisAccount base.Address
	if a, err := fl.GenesisAccount.Encode(enc); err != nil {
		return util.ErrInvalid.Errorf("Invalid genesis-account format, %q: %v", fl.GenesisAccount.String(), err)
	} else if err := a.IsValid(nil); err != nil {
		return util.ErrInvalid.Errorf("Invalid genesis-account address, %q: %v", fl.GenesisAccount.String(), err)
	} else {
		genesisAccount = a
	}

	am := types.NewAmount(fl.GenesisAmount.Big, fl.Currency.CID)
	if err := am.IsValid(nil); err != nil {
		return err
	}

	fl.currencyDesign = types.NewCurrencyDesign(fl.GenesisAmount.Big, fl.Currency.CID, fl.Decimal.Big, genesisAccount, po)
	return fl.currencyDesign.IsValid(nil)
}

type RegisterCurrencyCommand struct {
	BaseCommand
	OperationFlags
	CurrencyDesignFlags
	Node AddressFlag `arg:"" name:"node" help:"node address" required:"true"`
	node base.Address
}

func (cmd *RegisterCurrencyCommand) Run(pctx context.Context) error { // nolint:dupl
	if _, err := cmd.prepare(pctx); err != nil {
		return err
	}

	encs = cmd.Encoders
	enc = cmd.Encoder

	if err := cmd.parseFlags(); err != nil {
		return err
	}

	var op base.Operation
	if i, err := cmd.createOperation(); err != nil {
		return errors.Wrap(err, "create register-currency operation")
	} else if err := i.IsValid([]byte(cmd.OperationFlags.NetworkID)); err != nil {
		return errors.Wrap(err, "invalid register-currency operation")
	} else {
		cmd.Log.Debug().Interface("operation", i).Msg("operation loaded")

		op = i
	}

	PrettyPrint(cmd.Out, op)

	return nil
}

func (cmd *RegisterCurrencyCommand) parseFlags() error {
	if err := cmd.OperationFlags.IsValid(nil); err != nil {
		return err
	} else if err := cmd.CurrencyDesignFlags.IsValid(nil); err != nil {
		return err
	}

	a, err := cmd.Node.Encode(enc)
	if err != nil {
		return errors.Wrapf(err, "invalid node format, %q", cmd.Node.String())
	}
	cmd.node = a

	cmd.Log.Debug().Interface("currency-design", cmd.CurrencyDesignFlags.currencyDesign).Msg("currency design loaded")

	return nil
}

func (cmd *RegisterCurrencyCommand) createOperation() (currency.RegisterCurrency, error) {
	fact := currency.NewRegisterCurrencyFact([]byte(cmd.Token), cmd.currencyDesign)

	op, err := currency.NewRegisterCurrency(fact)
	if err != nil {
		return currency.RegisterCurrency{}, err
	}

	err = op.NodeSign(cmd.Privatekey, cmd.NetworkID.NetworkID(), cmd.node)
	if err != nil {
		return currency.RegisterCurrency{}, errors.Wrap(err, "create register-currency operation")
	}

	return op, nil
}
