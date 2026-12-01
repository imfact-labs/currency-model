package api

import (
	"net/http"
	"time"

	"github.com/gorilla/mux"
	mongodbstorage "github.com/imfact-labs/currency-model/digest/mongodb"
	"github.com/imfact-labs/currency-model/types"
	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/util"
	dutil "github.com/imfact-labs/mitum2/util"
	"github.com/pkg/errors"
)

func HandleManifestByHeight(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := LoadFromCache(hd.cache, CacheKeyPath(r), w); err == nil {
		return
	}

	var height base.Height
	switch h, err := parseHeightFromPath(mux.Vars(r)["height"]); {
	case err != nil:
		HTTP2ProblemWithError(
			w,
			newInvalidPathParameterError("height", err),
			http.StatusBadRequest,
		)

		return
	case h <= base.NilHeight:
		HTTP2ProblemWithError(
			w,
			newInvalidPathParameterError(
				"height",
				errors.Errorf("height must be greater than %d", base.NilHeight),
			),
			http.StatusBadRequest,
		)
		return
	default:
		height = h
	}

	v, err := handleManifestByHeightInGroup(hd, height)
	if err != nil {
		HTTP2HandleError(w, err)
	} else {
		HTTP2WriteHalBytes(hd.enc, w, v, http.StatusOK)
	}
}

func handleManifestByHeightInGroup(hd *Handlers, height base.Height,
) ([]byte, error) {
	m, ops, fee, confirmed, proposer, round, err := hd.database.ManifestByHeight(height)
	if err != nil {
		return nil, err
	}

	hal, err := buildManifestHal(hd, m, *ops, fee, confirmed, proposer, round)
	if err != nil {
		return nil, err
	}
	b, err := hd.enc.Marshal(hal)
	return b, err
}

func HandleManifestByHash(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	if err := LoadFromCache(hd.cache, CacheKeyPath(r), w); err == nil {
		return
	}

	var h util.Hash
	h, err := parseHashFromPath(mux.Vars(r)["hash"])
	if err != nil {
		HTTP2ProblemWithError(
			w,
			newInvalidPathParameterError("hash", err),
			http.StatusBadRequest,
		)

		return
	}

	v, err := handleManifestByHashInGroup(hd, h)
	if err != nil {
		HTTP2HandleError(w, err)
	} else {
		HTTP2WriteHalBytes(hd.enc, w, v, http.StatusOK)
	}
}

func handleManifestByHashInGroup(hd *Handlers, hash util.Hash,
) ([]byte, error) {
	m, ops, fee, confirmed, proposer, round, err := hd.database.ManifestByHash(hash)
	if err != nil {
		return nil, err
	}

	hal, err := buildManifestHal(hd, m, *ops, fee, confirmed, proposer, round)
	if err != nil {
		return nil, err
	}
	b, err := hd.enc.Marshal(hal)
	return b, err
}

func buildManifestHal(
	hd *Handlers, manifest base.Manifest, ops mongodbstorage.OperationItemInfo, fee []types.Amount,
	confirmed, proposer string, round uint64,
) (Hal, error) {
	height := manifest.Height()

	var hal Hal
	h, err := hd.CombineURL(HandlerPathManifestByHeight, "height", height.String())
	if err != nil {
		return nil, err
	}

	var m struct {
		base.Manifest
		Operations  mongodbstorage.OperationItemInfo `json:"operations"`
		Fee         []types.Amount                   `json:"fee"`
		ConfirmedAt string                           `json:"confirmed_at"`
		Proposer    string                           `json:"proposer"`
		Round       uint64                           `json:"round"`
	}

	m.Manifest = manifest
	m.Operations = ops
	m.Fee = fee
	m.ConfirmedAt = confirmed
	m.Proposer = proposer
	m.Round = round

	hal = NewBaseHal(m, NewHalLink(h, nil))

	// h, err = hd.CombineURL(HandlerPathManifestByHash, "hash", manifest.Hash().String())
	// if err != nil {
	// 	return nil, err
	// }
	// hal = hal.AddLink("alternate", NewHalLink(h, nil))

	h, err = hd.CombineURL(HandlerPathManifestByHeight, "height", (height + 1).String())
	if err != nil {
		return nil, err
	}
	hal = hal.AddLink("next", NewHalLink(h, nil))

	h, err = hd.CombineURL(HandlerPathBlockByHeight, "height", height.String())
	if err != nil {
		return nil, err
	}
	hal = hal.AddLink("block", NewHalLink(h, nil))

	for k := range halBlockTemplate {
		hal = hal.AddLink(k, halBlockTemplate[k])
	}

	return hal, nil
}

func HandleManifests(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	limit := ParseLimitQuery(r.URL.Query().Get("limit"))
	offset := ParseStringQuery(r.URL.Query().Get("offset"))
	reverse := ParseBoolQuery(r.URL.Query().Get("reverse"))

	cachekey := CacheKey(r.URL.Path, StringOffsetQuery(offset), StringBoolQuery("reverse", reverse))
	if err := LoadFromCache(hd.cache, cachekey, w); err == nil {
		return
	}

	height := base.NilHeight
	if len(offset) > 0 {
		ht, err := base.ParseHeightString(offset)
		if err != nil {
			HTTP2ProblemWithError(w, err, http.StatusBadRequest)

			return
		}
		height = ht
	}

	if v, err, shared := hd.rg.Do(cachekey, func() (interface{}, error) {
		i, filled, err := handleManifestsInGroup(hd, height, offset, reverse, limit)

		return []interface{}{i, filled}, err
	}); err != nil {
		HTTP2HandleError(w, err)
	} else {
		var b []byte
		var filled bool
		{
			l := v.([]interface{})
			b = l[0].([]byte)
			filled = l[1].(bool)
		}

		HTTP2WriteHalBytes(hd.enc, w, b, http.StatusOK)

		if !shared {
			expire := hd.expireNotFilled
			if len(offset) > 0 && filled {
				expire = time.Hour * 30
			}

			HTTP2WriteCache(w, cachekey, expire)
		}
	}
}

func handleManifestsInGroup(
	hd *Handlers,
	height base.Height,
	offset string,
	reverse bool,
	l int64,
) ([]byte, bool, error) {
	var limit int64
	if l < 0 {
		limit = hd.ItemsLimiter("manifests")
	} else {
		limit = l
	}

	var vas []Hal
	if err := hd.database.Manifests(
		true, reverse, height, limit,
		func(height base.Height, va base.Manifest, ops *mongodbstorage.OperationItemInfo, fee []types.Amount, confirmed, proposer string, round uint64) (bool, error) {
			if height <= base.GenesisHeight {
				return !reverse, nil
			}

			hal, err := buildManifestHal(hd, va, *ops, fee, confirmed, proposer, round)
			if err != nil {
				return false, err
			}
			vas = append(vas, hal)

			return true, nil
		},
	); err != nil {
		return nil, false, err
	} else if len(vas) < 1 {
		return nil, false, dutil.ErrNotFound.Errorf("manifests not found")
	}

	i, err := buildManifestsHAL(hd, vas, offset, reverse)
	if err != nil {
		return nil, false, err
	}
	b, err := hd.enc.Marshal(i)
	return b, int64(len(vas)) == limit, err
}

func buildManifestsHAL(hd *Handlers, vas []Hal, offset string, reverse bool) (Hal, error) {
	baseSelf, err := hd.CombineURL(HandlerPathManifests)
	if err != nil {
		return nil, err
	}
	self := baseSelf
	if len(offset) > 0 {
		self = AddQueryValue(baseSelf, StringOffsetQuery(offset))
	}
	if reverse {
		self = AddQueryValue(baseSelf, StringBoolQuery("reverse", reverse))
	}
	var hal Hal
	hal = NewBaseHal(vas, NewHalLink(self, nil))

	var nextoffset string
	if len(vas) > 0 {
		va := vas[len(vas)-1].Interface().(base.Manifest)
		nextoffset = va.Height().String()
	}

	if len(nextoffset) > 0 {
		next := baseSelf
		if len(nextoffset) > 0 {
			next = AddQueryValue(next, StringOffsetQuery(nextoffset))
		}

		if reverse {
			next = AddQueryValue(next, StringBoolQuery("reverse", reverse))
		}

		hal = hal.AddLink("next", NewHalLink(next, nil))
	}

	hal = hal.AddLink("reverse", NewHalLink(AddQueryValue(baseSelf, StringBoolQuery("reverse", !reverse)), nil))

	return hal, nil
}
