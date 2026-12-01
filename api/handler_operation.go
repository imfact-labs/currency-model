package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/imfact-labs/currency-model/digest"
	"github.com/imfact-labs/mitum2/util/valuehash"

	"github.com/imfact-labs/currency-model/operation/currency"

	"github.com/gorilla/mux"
	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/util"
	"github.com/pkg/errors"
	"go.mongodb.org/mongo-driver/v2/bson"
)

func HandleOperation(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	cachekey := CacheKeyPath(r)
	if err := LoadFromCache(hd.cache, cachekey, w); err == nil {
		return
	}

	h, err := parseHashFromPath(mux.Vars(r)["hash"])
	if err != nil {
		HTTP2ProblemWithError(
			w,
			newInvalidPathParameterError("hash", err),
			http.StatusBadRequest,
		)

		return
	}

	if v, err, shared := hd.rg.Do(cachekey, func() (interface{}, error) {
		return handleOperationInGroup(hd, h)
	}); err != nil {
		HTTP2HandleError(w, err)
	} else {
		HTTP2WriteHalBytes(hd.enc, w, v.([]byte), http.StatusOK)

		if !shared {
			HTTP2WriteCache(w, cachekey, hd.expireShortLived)
		}
	}
}

func handleOperationInGroup(hd *Handlers, h util.Hash) ([]byte, error) {
	var (
		va  digest.OperationValue
		err error
	)
	switch va, _, err = hd.database.Operation(h, true); {
	case err != nil:
		return nil, err
	//case !found:
	//return nil, util.ErrNotFound.Errorf("operation %v in handleOperation", h)
	default:
		hal, err := buildOperationHal(hd, va)
		if err != nil {
			return nil, err
		}
		hal = hal.AddLink("operation:{hash}", NewHalLink(HandlerPathOperation, nil).SetTemplated())
		hal = hal.AddLink("block:{height}", NewHalLink(HandlerPathBlockByHeight, nil).SetTemplated())

		return hd.enc.Marshal(hal)
	}
}

func HandleOperations(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	limit := ParseLimitQuery(r.URL.Query().Get("limit"))
	offset := ParseStringQuery(r.URL.Query().Get("offset"))
	reverse := ParseBoolQuery(r.URL.Query().Get("reverse"))

	cachekey := CacheKey(r.URL.Path, StringOffsetQuery(offset), StringBoolQuery("reverse", reverse))
	if err := LoadFromCache(hd.cache, cachekey, w); err == nil {
		return
	}

	if v, err, shared := hd.rg.Do(cachekey, func() (interface{}, error) {
		i, filled, err := handleOperationsInGroup(hd, offset, reverse, limit)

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

func handleOperationsInGroup(hd *Handlers, offset string, reverse bool, l int64) ([]byte, bool, error) {
	filter, err := buildOperationsFilterByOffset(offset, reverse)
	if err != nil {
		return nil, false, err
	}

	var vas []Hal
	var opsCount int64
	switch l, count, e := hd.loadOperationsHALFromDatabase(filter, reverse, l); {
	case e != nil:
		return nil, false, e
	case len(l) < 1:
		return nil, false, util.ErrNotFound.Errorf("Operations in handleOperations")
	default:
		vas = l
		opsCount = count
	}

	h, err := hd.CombineURL(HandlerPathOperations)
	if err != nil {
		return nil, false, err
	}
	hal := buildOperationsHal(h, vas, offset, reverse)
	if next := nextOffsetOfOperations(h, vas, reverse); len(next) > 0 {
		hal = hal.AddLink("next", NewHalLink(next, nil))
	}
	hal.AddExtras("total_operations", opsCount)

	b, err := hd.enc.Marshal(hal)
	return b, int64(len(vas)) == hd.ItemsLimiter("operations"), err
}

func HandleOperationsByHeight(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	limit := ParseLimitQuery(r.URL.Query().Get("limit"))
	offset := ParseStringQuery(r.URL.Query().Get("offset"))
	reverse := ParseBoolQuery(r.URL.Query().Get("reverse"))

	cachekey := CacheKey(r.URL.Path, StringOffsetQuery(offset), StringBoolQuery("reverse", reverse))
	if err := LoadFromCache(hd.cache, cachekey, w); err == nil {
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

	if v, err, shared := hd.rg.Do(cachekey, func() (interface{}, error) {
		i, filled, err := handleOperationsByHeightInGroup(hd, height, offset, reverse, limit)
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

func handleOperationsByHeightInGroup(
	hd *Handlers,
	height base.Height,
	offset string,
	reverse bool,
	l int64,
) ([]byte, bool, error) {
	filter, err := buildOperationsByHeightFilterByOffset(height, offset, reverse)
	if err != nil {
		return nil, false, err
	}

	var vas []Hal
	var opsCount int64
	switch l, count, e := hd.loadOperationsHALFromDatabase(filter, reverse, l); {
	case e != nil:
		return nil, false, e
	case len(l) < 1:
		return nil, false, util.ErrNotFound.Errorf("Operations in handleOperationsByHeight")
	default:
		vas = l
		opsCount = count
	}

	h, err := hd.CombineURL(HandlerPathOperationsByHeight, "height", height.String())
	if err != nil {
		return nil, false, err
	}
	hal := buildOperationsHal(h, vas, offset, reverse)
	if next := nextOffsetOfOperationsByHeight(h, vas, reverse); len(next) > 0 {
		hal = hal.AddLink("next", NewHalLink(next, nil))
	}
	hal.AddExtras("total_operations", opsCount)

	b, err := hd.enc.Marshal(hal)
	return b, int64(len(vas)) == hd.ItemsLimiter("operations"), err
}

func HandleOperationsByHash(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	hashes := ParseStringQuery(r.URL.Query().Get("hashes"))

	cacheKey := CacheKey(r.URL.Path, stringHashesQuery(hashes))
	if err := LoadFromCache(hd.cache, cacheKey, w); err == nil {
		return
	}

	if v, err, shared := hd.rg.Do(cacheKey, func() (interface{}, error) {
		i, err := handleOperationsByHashInGroup(hd, hashes)
		return i, err
	}); err != nil {
		HTTP2HandleError(w, err)
	} else {
		b := v.([]byte)

		HTTP2WriteHalBytes(hd.enc, w, b, http.StatusOK)

		if !shared {
			expire := hd.expireNotFilled
			HTTP2WriteCache(w, cacheKey, expire)
		}
	}
}

func handleOperationsByHashInGroup(
	hd *Handlers,
	hashes string,
) ([]byte, error) {
	filter, err := buildOperationsByHashesFilter(hashes)
	if err != nil {
		return nil, err
	}

	var vas []Hal
	var opsCount int64
	switch l, count, e := loadOperationsHALFromDatabaseByHash(hd, filter); {
	case e != nil:
		return nil, e
	case len(l) < 1:
		return nil, util.ErrNotFound.Errorf("Operations in handleOperationsByHash")
	default:
		vas = l
		opsCount = count
	}

	hal := hd.buildOperationsByHashHal(vas)
	hal.AddExtras("total_operations", opsCount)

	b, err := hd.enc.Marshal(hal)
	return b, err
}

func buildOperationHal(hd *Handlers, va digest.OperationValue) (Hal, error) {
	var hal Hal
	var h string
	var err error

	if va.IsZeroValue() {
		hal = NewEmptyHal()
	} else {
		h, err = hd.CombineURL(HandlerPathOperation, "hash", va.Operation().Fact().Hash().String())
		if err != nil {
			return nil, err
		}

		hal = NewBaseHal(va, NewHalLink(h, nil))

		h, err = hd.CombineURL(HandlerPathBlockByHeight, "height", va.Height().String())
		if err != nil {
			return nil, err
		}
		hal = hal.AddLink("block", NewHalLink(h, nil))
	}

	// h, err = hd.CombineURL(HandlerPathManifestByHeight, "height", va.Height().String())
	// if err != nil {
	// 	return nil, err
	// }

	// hal = hal.AddLink("manifest", NewHalLink(h, nil))

	if va.InState() {
		if t, ok := va.Operation().(currency.CreateAccount); ok {
			items := t.Fact().(currency.CreateAccountFact).Items()
			for i := range items {
				a, err := items[i].Address()
				if err != nil {
					return nil, err
				}
				address := a.String()

				h, err := hd.CombineURL(HandlerPathAccount, "address", address)
				if err != nil {
					return nil, err
				}
				keyHash := items[i].Keys().Hash().String()
				hal = hal.AddLink(
					fmt.Sprintf("new_account:%s", keyHash),
					NewHalLink(h, nil).
						SetProperty("key", keyHash).
						SetProperty("address", address),
				)
			}
		}
	}

	return hal, nil
}

func buildOperationsHal(baseSelf string, vas []Hal, offset string, reverse bool) Hal {
	var hal Hal

	self := baseSelf
	if len(offset) > 0 {
		self = AddQueryValue(baseSelf, StringOffsetQuery(offset))
	}
	if reverse {
		self = AddQueryValue(self, StringBoolQuery("reverse", reverse))
	}
	hal = NewBaseHal(vas, NewHalLink(self, nil))

	hal = hal.AddLink("reverse", NewHalLink(AddQueryValue(baseSelf, StringBoolQuery("reverse", !reverse)), nil))

	return hal
}

func (*Handlers) buildOperationsByHashHal(vas []Hal) Hal {
	var hal Hal
	hal = NewBaseHal(vas, NewHalLink("", nil))

	return hal
}

func buildOperationsFilterByOffset(offset string, reverse bool) (bson.M, error) {
	filter := bson.M{}
	if len(offset) > 0 {
		height, index, err := parseOffset(offset)
		if err != nil {
			return nil, err
		}

		if reverse {
			filter["$or"] = []bson.M{
				{"height": bson.M{"$lt": height}},
				{"$and": []bson.M{
					{"height": height},
					{"index": bson.M{"$lt": index}},
				}},
			}
		} else {
			filter["$or"] = []bson.M{
				{"height": bson.M{"$gt": height}},
				{"$and": []bson.M{
					{"height": height},
					{"index": bson.M{"$gt": index}},
				}},
			}
		}
	}

	return filter, nil
}

func buildOperationsByHeightFilterByOffset(height base.Height, offset string, reverse bool) (bson.M, error) {
	var filter bson.M
	if len(offset) < 1 {
		return bson.M{"height": height}, nil
	}

	index, err := strconv.ParseUint(offset, 10, 64)
	if err != nil {
		return nil, errors.Wrap(err, "invalid index of offset")
	}

	if reverse {
		filter = bson.M{
			"height": height,
			"index":  bson.M{"$lt": index},
		}
	} else {
		filter = bson.M{
			"height": height,
			"index":  bson.M{"$gt": index},
		}
	}

	return filter, nil
}

const maxHashCount = 40

func buildOperationsByHashesFilter(hashes string) (bson.M, error) {
	var filter bson.M
	if len(hashes) < 1 {
		return nil, errors.Errorf("empty hashes")
	}

	hashStrArr := strings.Split(hashes, ",")
	if len(hashStrArr) > maxHashCount {
		return nil, errors.Errorf("total hash count, %v is over max hash count, %v", len(hashStrArr), maxHashCount)
	}

	var hashArr []util.Hash
	for i := range hashStrArr {
		h := valuehash.NewBytesFromString(hashStrArr[i])

		err := h.IsValid(nil)
		if err != nil {
			return nil, err
		}
		hashArr = append(hashArr, h)
	}

	filter = bson.M{
		"fact": bson.M{
			"$in": hashArr,
		},
	}

	return filter, nil
}

func nextOffsetOfOperations(baseSelf string, vas []Hal, reverse bool) string {
	var nextoffset string
	if len(vas) > 0 {
		va := vas[len(vas)-1].Interface().(digest.OperationValue)
		nextoffset = buildOffset(va.Height(), va.Index())
	}

	if len(nextoffset) < 1 {
		return ""
	}

	next := baseSelf
	if len(nextoffset) > 0 {
		next = AddQueryValue(next, StringOffsetQuery(nextoffset))
	}

	if reverse {
		next = AddQueryValue(next, StringBoolQuery("reverse", reverse))
	}

	return next
}

func nextOffsetOfOperationsByHeight(baseSelf string, vas []Hal, reverse bool) string {
	var nextoffset string
	if len(vas) > 0 {
		va := vas[len(vas)-1].Interface().(digest.OperationValue)
		nextoffset = fmt.Sprintf("%d", va.Index())
	}

	if len(nextoffset) < 1 {
		return ""
	}

	next := baseSelf
	if len(nextoffset) > 0 {
		next = AddQueryValue(next, StringOffsetQuery(nextoffset))
	}

	if reverse {
		next = AddQueryValue(next, StringBoolQuery("reverse", reverse))
	}

	return next
}

func (hd *Handlers) loadOperationsHALFromDatabase(filter bson.M, reverse bool, l int64) ([]Hal, int64, error) {
	var limit int64
	if l < 0 {
		limit = hd.ItemsLimiter("operations")
	} else {
		limit = l
	}

	var vas []Hal
	var opsCount int64
	if err := hd.database.Operations(
		filter, true, reverse, limit,
		func(_ util.Hash, va digest.OperationValue, count int64) (bool, error) {
			hal, err := buildOperationHal(hd, va)
			if err != nil {
				return false, err
			}
			vas = append(vas, hal)
			opsCount = count
			return true, nil
		},
	); err != nil {
		return nil, opsCount, err
	} else if len(vas) < 1 {
		return nil, opsCount, nil
	}

	return vas, opsCount, nil
}

func loadOperationsHALFromDatabaseByHash(hd *Handlers, filter bson.M) ([]Hal, int64, error) {
	var vas []Hal
	var opsCount int64
	if err := hd.database.OperationsByHash(
		filter,
		func(_ util.Hash, va digest.OperationValue, count int64) (bool, error) {
			hal, err := buildOperationHal(hd, va)
			if err != nil {
				return false, err
			}
			vas = append(vas, hal)
			opsCount = count
			return true, nil
		},
	); err != nil {
		return nil, opsCount, err
	} else if len(vas) < 1 {
		return nil, opsCount, nil
	}

	return vas, opsCount, nil
}
