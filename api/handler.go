package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/handlers"
	"github.com/gorilla/mux"
	"github.com/imfact-labs/currency-model/api/network"
	"github.com/imfact-labs/currency-model/digest"
	"github.com/imfact-labs/currency-model/types"
	"github.com/imfact-labs/currency-model/utils"
	"github.com/imfact-labs/mitum2/base"
	"github.com/imfact-labs/mitum2/launch"
	"github.com/imfact-labs/mitum2/network/quicmemberlist"
	"github.com/imfact-labs/mitum2/network/quicstream"
	"github.com/imfact-labs/mitum2/util"
	"github.com/imfact-labs/mitum2/util/encoder"
	"github.com/imfact-labs/mitum2/util/logging"
	"github.com/pkg/errors"
	"github.com/rs/zerolog"
	"golang.org/x/sync/singleflight"
	"golang.org/x/time/rate"
)

var (
	HTTP2EncoderHintHeader = http.CanonicalHeaderKey("x-mitum-encoder-hint")
	HALMimetype            = "application/hal+json; charset=utf-8"
	PlainTextMimetype      = "text/plain; charset=utf-8"
	PrometheusTextMimetype = "text/plain; version=0.0.4"
)

var (
	HandlerPathNodeInfo                   = `/`
	HandlerPathNodeInfoProm               = `/info/prom`
	HandlerPathNodeMetric                 = `/metrics`
	HandlerPathNodeMetricProm             = `/metrics/prom`
	HandlerPathCurrencies                 = `/currency`
	HandlerPathCurrency                   = `/currency/{currency_id:` + types.ReCurrencyID + `}`
	HandlerPathManifests                  = `/block/manifests`
	HandlerPathOperations                 = `/block/operations`
	HandlerPathOperationsByHash           = `/block/operations/facts`
	HandlerPathOperation                  = `/block/operation/{hash:(?i)[0-9a-z][0-9a-z]+}`
	HandlerPathBlockByHeight              = `/block/{height:[0-9]+}`
	HandlerPathBlockByHash                = `/block/{hash:(?i)[0-9a-z][0-9a-z]+}`
	HandlerPathOperationsByHeight         = `/block/{height:[0-9]+}/operations`
	HandlerPathManifestByHeight           = `/block/{height:[0-9]+}/manifest`
	HandlerPathManifestByHash             = `/block/{hash:(?i)[0-9a-z][0-9a-z]+}/manifest`
	HandlerPathAccount                    = `/account/{address:(?i)` + types.REStringAddressString + `}`            // revive:disable-line:line-length-limit
	HandlerPathAccountOperations          = `/account/{address:(?i)` + types.REStringAddressString + `}/operations` // revive:disable-line:line-length-limit
	HandlerPathAccounts                   = `/accounts`
	HandlerPathOperationBuildFactTemplate = `/builder/operation/fact/template/{fact:[\w][\w\-]*}`
	HandlerPathOperationBuildFact         = `/builder/operation/fact`
	HandlerPathOperationBuildSign         = `/builder/operation/sign`
	HandlerPathOperationBuild             = `/builder/operation`
	HandlerPathSend                       = `/builder/send`
	HandlerPathQueueSend                  = `/builder/send/queue`
	HandlerPathMemberlist                 = `/memberlist`
	HandelrPathEventOperation             = `/event/operation/{hash:(?i)[0-9a-z][0-9a-z]+}`
	HandelrPathEventAccount               = `/event/account/{address:(?i)` + types.REStringAddressString + `}`
	HandlerPathEventContract              = `/event/contract/{address:(?i)` + types.REStringAddressString + `}`
)

var (
	UnknownProblem     = NewProblem(DefaultProblemType, "unknown problem occurred")
	UnknownProblemJSON []byte
)

const (
	ExpireFilled     = time.Second * 3
	ExpireShortLived = time.Millisecond * 100
	ExpireLongLived  = time.Hour * 3000
)

var GlobalItemsLimit int64 = 10

func init() {
	if b, err := utils.JSON.Marshal(UnknownProblem); err != nil {
		panic(err)
	} else {
		UnknownProblemJSON = b
	}
}

type HandlerFunc func(*Handlers, http.ResponseWriter, *http.Request)

type Handlers struct {
	*zerolog.Logger
	networkID        base.NetworkID
	encs             *encoder.Encoders
	enc              encoder.Encoder
	database         *digest.Database
	cache            Cache
	queue            chan RequestWrapper
	node             quicstream.ConnInfo
	send             func(interface{}) (base.Operation, error)
	client           func() (*quicstream.ConnectionPool, *quicmemberlist.Memberlist, []quicstream.ConnInfo, error)
	router           *mux.Router
	routes           map[ /* path */ string]*mux.Route
	ItemsLimiter     func(string /* request type */) int64
	rg               *singleflight.Group
	expireNotFilled  time.Duration
	expireShortLived time.Duration
	expireLongLived  time.Duration
}

func NewHandlers(
	ctx context.Context,
	networkID base.NetworkID,
	encs *encoder.Encoders,
	enc encoder.Encoder,
	st *digest.Database,
	cache Cache,
	router *mux.Router,
	queue chan RequestWrapper,
	node quicstream.ConnInfo,
) *Handlers {
	var log *logging.Logging
	if err := util.LoadFromContextOK(ctx, launch.LoggingContextKey, &log); err != nil {
		return nil
	}

	router.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		HTTP2WriteProblem(
			w,
			NewProblem(
				"not-found",
				"Requested resource was not found.",
			).SetDetail("No API route matches the requested path."),
			http.StatusNotFound,
		)
	})

	return &Handlers{
		Logger:           log.Log(),
		networkID:        networkID,
		encs:             encs,
		enc:              enc,
		database:         st,
		cache:            cache,
		queue:            queue,
		node:             node,
		router:           router,
		routes:           map[string]*mux.Route{},
		ItemsLimiter:     DefaultItemsLimiter,
		rg:               &singleflight.Group{},
		expireNotFilled:  ExpireFilled,
		expireShortLived: ExpireShortLived,
		expireLongLived:  ExpireLongLived,
	}
}

func (hd *Handlers) Initialize() error {
	cors := handlers.CORS(
		handlers.AllowedMethods([]string{"GET", "HEAD", "POST", "PUT", "OPTIONS"}),
		handlers.AllowedHeaders([]string{"content-type"}),
		handlers.AllowedOrigins([]string{"*"}),
		handlers.AllowCredentials(),
	)
	hd.router.Use(cors)

	//hd.setHandlers(digest)

	return nil
}

func (hd *Handlers) SetLimiter(f func(string) int64) *Handlers {
	hd.ItemsLimiter = f

	return hd
}

func (hd *Handlers) RG() *singleflight.Group {
	return hd.rg
}

func (hd *Handlers) Cache() Cache {
	return hd.cache
}

func (hd *Handlers) ExpireNotFilled() time.Duration {
	return hd.expireNotFilled
}

func (hd *Handlers) ExpireShortLived() time.Duration {
	return hd.expireShortLived
}

func (hd *Handlers) ExpireLongLived() time.Duration {
	return hd.expireLongLived
}

func (hd *Handlers) Encoders() *encoder.Encoders {
	return hd.encs
}

func (hd *Handlers) SetEncoders(encoders *encoder.Encoders) {
	hd.encs = encoders
}

func (hd *Handlers) Encoder() encoder.Encoder {
	return hd.enc
}

func (hd *Handlers) SetEncoder(encoder encoder.Encoder) {
	hd.enc = encoder
}

func (hd *Handlers) Database() *digest.Database {
	return hd.database
}

func (hd *Handlers) Router() *mux.Router {
	return hd.router
}

func (hd *Handlers) Routes() map[string]*mux.Route {
	return hd.routes
}

func (hd *Handlers) Handler() http.Handler {
	return network.HTTPLogHandler(hd.router, hd.Logger)
}

func (hd *Handlers) SetHandler(prefix string, h HandlerFunc, useCache bool, rps, burst int) *mux.Route {
	var handler http.Handler
	nHandler := func(w http.ResponseWriter, req *http.Request) {
		func(w http.ResponseWriter, req *http.Request) {
			h(hd, w, req)
		}(w, req)
	}
	if !useCache {
		handler = http.HandlerFunc(nHandler)
	} else {
		ch := NewCachedHTTPHandler(hd.cache, nHandler)

		handler = ch
	}

	var name string
	if prefix == "" || prefix == "/" {
		name = "root"
	} else {
		name = prefix
	}

	var route *mux.Route
	if r := hd.router.Get(name); r != nil {
		route = r
	} else {
		route = hd.router.Name(name)
	}

	handler = RateLimiter(rps, burst)(handler)

	/*
		if rules, found := hd.rateLimit[prefix]; found {
			handler = process.NewRateLimitMiddleware(
				process.NewRateLimit(rules, limiter.Rate{Limit: -1}), // NOTE by default, unlimited
				hd.rateLimitStore,
			).Middleware(handler)

			hd.Log().Debug().Str("prefix", prefix).Msg("ratelimit middleware attached")
		}
	*/

	route = route.
		Path(prefix).
		Handler(handler)

	hd.routes[prefix] = route

	return route
}

func (hd *Handlers) CombineURL(path string, pairs ...string) (string, error) {
	if n := len(pairs); n%2 != 0 {
		return "", errors.Errorf("Combine url; uneven pairs to combine url")
	} else if n < 1 {
		u, err := hd.routes[path].URL()
		if err != nil {
			return "", errors.Wrap(err, "combine url")
		}
		return u.String(), nil
	}

	u, err := hd.routes[path].URLPath(pairs...)
	if err != nil {
		return "", errors.Wrap(err, "combine url")
	}
	return u.String(), nil
}

func CacheKeyPath(r *http.Request) string {
	return r.URL.Path
}

func CacheKey(key string, s ...string) string {
	var l []string
	var notempty bool
	for i := len(s) - 1; i >= 0; i-- {
		a := s[i]

		if !notempty {
			if len(strings.TrimSpace(a)) < 1 {
				continue
			}
			notempty = true
		}

		l = append(l, a)
	}

	r := make([]string, len(l))
	for i := range l {
		r[len(l)-1-i] = l[i]
	}

	return fmt.Sprintf("%s-%s", key, strings.Join(r, ","))
}

func DefaultItemsLimiter(string) int64 {
	return GlobalItemsLimit
}

func RateLimiter(rps int, burst int) func(http.Handler) http.Handler {
	if rps <= 0 {
		// Rate limiting is disabled
		return func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r)
			})
		}
	}

	limiter := rate.NewLimiter(rate.Limit(rps), burst)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !limiter.Allow() {
				http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
