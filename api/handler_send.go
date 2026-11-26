package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/imfact-labs/currency-model/common"
	"github.com/imfact-labs/mitum2/base"
	isaacnetwork "github.com/imfact-labs/mitum2/isaac/network"
	"github.com/imfact-labs/mitum2/network/quicmemberlist"
	"github.com/imfact-labs/mitum2/network/quicstream"
	"github.com/pkg/errors"
)

func HandleQueueSend(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	body := &bytes.Buffer{}
	if _, err := io.Copy(body, r.Body); err != nil {
		HTTP2ProblemWithError(w, err, http.StatusInternalServerError)
		return
	}
	var req = RequestWrapper{body: body}
	hd.queue <- req
	HTTP2WriteHal(hd.enc, w, NewBaseHal("Send operation successfully", HalLink{}), http.StatusOK)
}

func HandleSend(hd *Handlers, w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	body := &bytes.Buffer{}
	defer body.Reset()
	if _, err := io.Copy(body, r.Body); err != nil {
		HTTP2ProblemWithError(w, err, http.StatusInternalServerError)
		return
	}

	var hal Hal
	var v json.RawMessage
	if err := json.Unmarshal(body.Bytes(), &v); err != nil {
		HTTP2ProblemWithError(w, common.ErrDecodeJson.Wrap(err), http.StatusBadRequest)
		return
	} else if hinter, err := hd.enc.Decode(body.Bytes()); err != nil {
		nerr := err
		if !errors.Is(err, common.ErrDecodeJson) {
			nerr = common.ErrDecodeJson.Wrap(err)
		}
		HTTP2ProblemWithError(w, nerr, http.StatusBadRequest)
		return
	} else if h, err := sendItem(hd, hinter); err != nil {
		HTTP2ProblemWithError(w, err, http.StatusBadRequest)
		return
	} else {
		hal = h
	}
	HTTP2WriteHal(hd.enc, w, hal, http.StatusOK)
}

func sendItem(hd *Handlers, v interface{}) (Hal, error) {
	return sendOperation(hd, v)
}

func sendOperation(hd *Handlers, v interface{}) (Hal, error) {
	op, ok := v.(base.Operation)
	if !ok {
		return nil, errors.Errorf("expected Operation, not %T", v)
	}

	connectionPool, memberList, nodeList, err := hd.client()
	if err != nil {
		return nil, err
	}

	client := isaacnetwork.NewBaseClient(
		hd.encs,
		hd.enc,
		connectionPool.Dial,
		func() error { return nil },
	)

	overallCtx, overallCancel := context.WithTimeout(
		context.Background(),
		3*time.Second,
	)
	defer overallCancel()

	connInfo := make(map[string]quicstream.ConnInfo)
	memberList.Members(func(node quicmemberlist.Member) bool {
		connInfo[node.ConnInfo().String()] = node.ConnInfo()

		return true
	})

	for _, c := range nodeList {
		connInfo[c.String()] = c
	}

	var wg sync.WaitGroup
	resultCh := make(chan operationFanoutResult, len(connInfo))

	for _, ci := range connInfo {
		wg.Add(1)

		go func(node quicstream.ConnInfo) {
			defer wg.Done()

			attempts := 1

			attemptCtx, attemptCancel := context.WithTimeout(
				overallCtx,
				time.Second,
			)
			_, sendErr := client.SendOperation(attemptCtx, node, op)
			attemptCancel()

			if sendErr != nil {
				attempts++

				retryCtx, retryCancel := context.WithTimeout(
					overallCtx,
					time.Second,
				)
				_, sendErr = client.SendOperation(retryCtx, node, op)
				retryCancel()
			}

			resultCh <- operationFanoutResult{
				node:     node.String(),
				self:     node.String() == hd.node.String(),
				attempts: attempts,
				err:      sendErr,
			}
		}(ci)
	}

	go func() {
		wg.Wait()
		close(resultCh)
	}()

	results := make([]operationFanoutResult, 0, len(connInfo))
	accepted := 0
	acceptedSelf := 0
	acceptedRemote := 0

	for result := range resultCh {
		results = append(results, result)

		if result.err != nil {
			continue
		}

		accepted++
		if result.self {
			acceptedSelf++
		} else {
			acceptedRemote++
		}
	}

	if accepted < 1 {
		return nil, newOperationFanoutProblem(results)
	}

	hd.Debug().
		Int("targets", len(results)).
		Int("accepted", accepted).
		Int("accepted_self", acceptedSelf).
		Int("accepted_remote", acceptedRemote).
		Msg("operation fan-out accepted")

	return buildSealHal(op)
}

func buildSealHal(op base.Operation) (Hal, error) {
	var hal Hal = NewBaseHal(op, HalLink{})

	return hal, nil
}
