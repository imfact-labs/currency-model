package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/imfact-labs/currency-model/common"
	"github.com/imfact-labs/currency-model/utils"
	"github.com/imfact-labs/mitum2/util"
	"github.com/imfact-labs/mitum2/util/hint"
	"github.com/pkg/errors"
)

const (
	ProblemMimetype    = "application/problem+json; charset=utf-8"
	ProblemNamespace   = "https://github.com/imfact-labs/mitum-currency/v3/problems"
	DefaultProblemType = "others"
)

var (
	ProblemHint = hint.MustNewHint("mitum-currency-problem-v0.0.1")
)

type ProblemProvider interface {
	Problem() Problem
}

type ProblemStatusProvider interface {
	ProblemProvider
	ProblemStatus() int
}

type Problem struct {
	t      string
	title  string
	detail string
	extra  map[string]interface{}
}

func NewProblem(t, title string) Problem {
	return Problem{t: t, title: title}
}

func NewProblemFromError(err error, status int) Problem {
	switch {
	case errors.Is(err, common.ErrDecodeJson):
		return withProblemCause(
			NewProblem(
				"invalid-json",
				"Invalid JSON request.",
			).SetDetail("The request body could not be decoded."),
			err,
		)

	case errors.Is(err, common.ErrUserSignInvalid):
		return withProblemCause(
			NewProblem(
				"invalid-user-signing",
				"User signature verification failed.",
			).SetDetail("The user signature is invalid."),
			err,
		)

	case errors.Is(err, common.ErrSignInvalid):
		return withProblemCause(
			NewProblem(
				"invalid-operation-signing",
				"Operation signature verification failed.",
			).SetDetail("The operation signature is invalid."),
			err,
		)

	case errors.Is(err, common.ErrOperationInvalid):
		return withProblemCause(
			NewProblem(
				"invalid-operation",
				"Invalid operation.",
			).SetDetail("The operation does not satisfy validation requirements."),
			err,
		)

	case errors.Is(err, util.ErrNotFound):
		return withProblemCause(
			NewProblem(
				"not-found",
				"Requested resource was not found.",
			).SetDetail("The requested resource does not exist."),
			err,
		)

	case status >= http.StatusInternalServerError:
		return NewProblem(
			"internal-error",
			"Internal server error.",
		).SetDetail("An unexpected error occurred.")

	default:
		return withProblemCause(
			NewProblem(
				"invalid-request",
				"Invalid request.",
			).SetDetail("The request could not be processed."),
			err,
		)
	}
}

func (pr Problem) MarshalJSON() ([]byte, error) {
	result := map[string]interface{}{
		"type":  makeProblemNamespace(pr.t),
		"title": pr.title,
	}

	if len(pr.detail) > 0 {
		result["detail"] = pr.detail
	}

	for key, value := range pr.extra {
		if _, found := result[key]; !found {
			result[key] = value
		}
	}

	return utils.JSON.Marshal(result)
}

func (Problem) Hint() hint.Hint {
	return ProblemHint
}

func (pr Problem) Error() string {
	return pr.title
}

func (pr Problem) SetTitle(title string) Problem {
	pr.title = title

	return pr
}

func (pr Problem) SetDetail(detail string) Problem {
	pr.detail = detail

	return pr
}

func (pr Problem) SetExtra(key string, value interface{}) Problem {
	if pr.extra == nil {
		pr.extra = map[string]interface{}{}
	}

	pr.extra[key] = value

	return pr
}

type APIProblemCause struct {
	Message string `json:"message"`
}

type apiProblemError struct {
	problem     Problem
	status      int
	err         error
	exposeError bool
}

func (e apiProblemError) Error() string {
	if e.err == nil {
		return e.problem.Error()
	}

	return e.err.Error()
}

func (e apiProblemError) Unwrap() error {
	return e.err
}

func (e apiProblemError) Problem() Problem {
	p := e.problem

	if e.exposeError && e.err != nil {
		p = p.SetExtra("error", APIProblemCause{
			Message: e.err.Error(),
		})
	}

	return p
}

func (e apiProblemError) ProblemStatus() int {
	return e.status
}

func newAPIProblemError(
	problem Problem,
	status int,
	err error,
	exposeError bool,
) error {
	return apiProblemError{
		problem:     problem,
		status:      status,
		err:         err,
		exposeError: exposeError,
	}
}

func newMissingRequiredParameterError(name string, err error) error {
	if err == nil {
		err = fmt.Errorf("%s is missing", name)
	}

	return newAPIProblemError(
		NewProblem(
			"missing-required-parameter",
			"Required parameter is missing.",
		).SetDetail(fmt.Sprintf(`The "%s" parameter is required.`, name)),
		http.StatusBadRequest,
		err,
		true,
	)
}

func newInvalidPathParameterError(name string, err error) error {
	return newAPIProblemError(
		NewProblem(
			"invalid-request",
			"Invalid request.",
		).SetDetail(fmt.Sprintf(`The "%s" path parameter is invalid.`, name)),
		http.StatusBadRequest,
		err,
		true,
	)
}

func newInvalidQueryParameterError(name string, err error) error {
	return newAPIProblemError(
		NewProblem(
			"invalid-query-parameter",
			"Invalid query parameter.",
		).SetDetail(fmt.Sprintf(`The "%s" query parameter is invalid.`, name)),
		http.StatusBadRequest,
		err,
		true,
	)
}

func makeProblemNamespace(t string) string {
	return fmt.Sprintf("%s/%s", ProblemNamespace, t)
}

func parseProblemNamespace(s string) (string, error) {
	if !strings.HasPrefix(s, ProblemNamespace) {
		return "", errors.Errorf("Invalid problem namespace, %v", s)
	}

	return s[len(ProblemNamespace)+1:], nil
}

func makeSplitedError(err error) (title, detail string) {
	if len(err.Error()) < 1 {
		return "", ""
	}

	errorSlice := strings.Split(err.Error(), ";")

	switch {
	case len(errorSlice) > 2:
		return strings.Join(errorSlice[:len(errorSlice)], ""), errorSlice[len(errorSlice)-1]
	case len(errorSlice) < 2:
		return errorSlice[0], errorSlice[0]
	default:
		return strings.TrimSpace(err.Error()), strings.TrimSpace(errorSlice[1])
	}
}

func withProblemCause(p Problem, err error) Problem {
	if err == nil {
		return p
	}

	return p.SetExtra("error", APIProblemCause{
		Message: err.Error(),
	})
}
