package api

import (
	"net/http"
	"sort"
	"strings"
)

type OperationDelivery struct {
	Targets         int `json:"targets"`
	Accepted        int `json:"accepted"`
	AcceptedSelf    int `json:"accepted_self"`
	AcceptedRemote  int `json:"accepted_remote"`
	Rejected        int `json:"rejected"`
	TransportFailed int `json:"transport_failed"`
	Attempts        int `json:"attempts"`
}

type OperationFanoutErrorGroup struct {
	Message         string   `json:"message"`
	Nodes           []string `json:"nodes"`
	AttemptsPerNode int      `json:"attempts_per_node"`
}

type operationFanoutResult struct {
	node     string
	self     bool
	attempts int
	err      error
}

type operationFanoutProblem struct {
	outcome  string
	delivery OperationDelivery
	errors   []OperationFanoutErrorGroup
}

func (e operationFanoutProblem) Error() string {
	return "operation fan-out failed"
}

func (e operationFanoutProblem) ProblemStatus() int {
	if e.outcome == "rejected" {
		return http.StatusBadRequest
	}

	return http.StatusServiceUnavailable
}

func (e operationFanoutProblem) Problem() Problem {
	title := "Operation delivery could not be confirmed."
	detail := "No target accepted the operation."
	problemType := "operation-fanout-undetermined"

	if e.outcome == "rejected" {
		problemType = "operation-fanout-rejected"
		title = "Operation was rejected by all targets."
	}

	return NewProblem(problemType, title).
		SetDetail(detail).
		SetExtra("outcome", e.outcome).
		SetExtra("delivery", e.delivery).
		SetExtra("errors", e.errors)
}

func newOperationFanoutProblem(results []operationFanoutResult) error {
	delivery := OperationDelivery{
		Targets: len(results),
	}

	grouped := map[string]*OperationFanoutErrorGroup{}
	allRejected := true

	for i := range results {
		result := results[i]
		delivery.Attempts += result.attempts

		if result.err == nil {
			delivery.Accepted++
			if result.self {
				delivery.AcceptedSelf++
			} else {
				delivery.AcceptedRemote++
			}

			continue
		}

		if isOperationFanoutRejected(result.err) {
			delivery.Rejected++
		} else {
			delivery.TransportFailed++
			allRejected = false
		}

		message := operationFanoutErrorMessage(result.err)
		group, found := grouped[message]
		if !found {
			group = &OperationFanoutErrorGroup{
				Message:         message,
				AttemptsPerNode: result.attempts,
			}
			grouped[message] = group
		}

		group.Nodes = append(group.Nodes, result.node)
	}

	if delivery.Rejected < 1 {
		allRejected = false
	}

	groups := make([]OperationFanoutErrorGroup, 0, len(grouped))
	for _, group := range grouped {
		sort.Strings(group.Nodes)
		groups = append(groups, *group)
	}

	sort.Slice(groups, func(i, j int) bool {
		return groups[i].Message < groups[j].Message
	})

	outcome := "undetermined"
	if allRejected {
		outcome = "rejected"
	}

	return operationFanoutProblem{
		outcome:  outcome,
		delivery: delivery,
		errors:   groups,
	}
}

// 현재 remote error가 문자열로 전달되는 제약 때문에,
// "handle new operation:" 응답만 명시적인 node rejection으로 본다.
func isOperationFanoutRejected(err error) bool {
	return strings.Contains(err.Error(), "handle new operation:")
}

func operationFanoutErrorMessage(err error) string {
	const prefix = "handle new operation: "

	return strings.TrimPrefix(err.Error(), prefix)
}
