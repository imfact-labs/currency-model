package steps

import (
	"context"
	"fmt"

	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/util"
	"github.com/imfact-labs/mitum2/util/hint"
	"github.com/imfact-labs/mitum2/util/ps"
)

var (
	PNameGenesisExtensions      = ps.Name("mitum-currency-genesis-extensions")
	GenesisExtensionsContextKey = util.ContextKey("mitum-currency-genesis-extensions")
)

type GenesisExtension interface {
	FactHint() hint.Hint

	BuildGenesisOperation(
		local base.LocalNode,
		networkID base.NetworkID,
		fact base.Fact,
	) (base.Operation, error)

	ValidateGenesisFacts([]base.Fact) error
}

type GenesisExtensionRegistry struct {
	extensions []GenesisExtension
}

func NewGenesisExtensionRegistry() *GenesisExtensionRegistry {
	return &GenesisExtensionRegistry{}
}

func (r *GenesisExtensionRegistry) Add(extension GenesisExtension) error {
	if r == nil || extension == nil {
		return fmt.Errorf("nil genesis extension")
	}

	ht := extension.FactHint()
	if ht.IsEmpty() {
		return fmt.Errorf("empty genesis extension hint")
	}

	for i := range r.extensions {
		existing := r.extensions[i].FactHint()
		if ht.IsCompatible(existing) || existing.IsCompatible(ht) {
			return fmt.Errorf("duplicated compatible genesis extension, %q", ht)
		}
	}

	r.extensions = append(r.extensions, extension)

	return nil
}

func (r *GenesisExtensionRegistry) Find(ht hint.Hint) (GenesisExtension, bool) {
	if r == nil {
		return nil, false
	}

	for i := range r.extensions {
		extension := r.extensions[i]
		if ht.IsCompatible(extension.FactHint()) {
			return extension, true
		}
	}

	return nil, false
}

func (r *GenesisExtensionRegistry) ValidateFacts(facts []base.Fact) error {
	if r == nil {
		return nil
	}

	for i := range r.extensions {
		extension := r.extensions[i]
		if err := extension.ValidateGenesisFacts(facts); err != nil {
			return err
		}
	}

	return nil
}

func PGenesisExtensions(pctx context.Context) (context.Context, error) {
	return context.WithValue(
		pctx,
		GenesisExtensionsContextKey,
		NewGenesisExtensionRegistry(),
	), nil
}
