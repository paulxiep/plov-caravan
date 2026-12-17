package main

// What the runner demands of every HTTP answer it observes in the start-up
// modes and while it waits for a server to become ready, whatever the status:
// the response headers of wire/wire-v2.md §2, and one whole body of §3 that
// its status allows.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/paulxiep/caravan/conformance/wire"
)

// httpAnswer is one answer as the server under test sent it.
type httpAnswer struct {
	status int
	header http.Header
	body   []byte
	cut    error // what ended the body before its end, if anything did
}

func readAnswer(resp *http.Response) httpAnswer {
	body, err := io.ReadAll(resp.Body)
	return httpAnswer{status: resp.StatusCode, header: resp.Header, body: body, cut: err}
}

// errorCodes are the codes each error status may carry (wire-v2.md §3).
var errorCodes = map[int][]string{
	http.StatusBadRequest:            {wire.CodeUnsupportedVersion, wire.CodeInterfaceMismatch, wire.CodeBadRequest, wire.CodeBadArgument},
	http.StatusUnauthorized:          {wire.CodeUnauthenticated},
	http.StatusNotFound:              {wire.CodeUnknownInterface, wire.CodeUnknownMethod},
	http.StatusRequestEntityTooLarge: {wire.CodePayloadTooLarge},
	http.StatusInternalServerError:   {wire.CodeInternal},
	http.StatusServiceUnavailable:    {wire.CodeUnavailable},
}

// checkHealth checks an answer to GET /_caravan/health: 200 with exactly
// {"ok": true}, or 503 with the error "unavailable".
func (a httpAnswer) checkHealth() error {
	switch a.status {
	case http.StatusOK:
		return a.check(func() error { return wire.ValidateReadyHealthEnvelope(a.body) })
	case http.StatusServiceUnavailable:
		_, err := a.checkError()
		return err
	}
	return a.fault(errors.New("a health check is answered 200 or 503"))
}

// checkSuccess checks the 200 answer of a call that does not fail, and
// returns its result.
func (a httpAnswer) checkSuccess() (result json.RawMessage, err error) {
	err = a.check(func() error {
		result, err = wire.ValidateSuccessEnvelope(a.body)
		return err
	})
	return result, err
}

// checkError checks an answer of any other status, and returns its code.
func (a httpAnswer) checkError() (code string, err error) {
	err = a.check(func() error {
		allowed, known := errorCodes[a.status]
		if !known {
			return errors.New("no answer has this status")
		}
		if code, _, _, err = wire.ValidateErrorEnvelope(a.body); err != nil {
			return err
		}
		if !slices.Contains(allowed, code) {
			return fmt.Errorf("the code %q does not belong to this status", code)
		}
		return nil
	})
	return code, err
}

// check checks the headers, that the body is complete, and then the body.
func (a httpAnswer) check(body func() error) error {
	err := wire.ValidateResponseHeaders(a.header)
	if err == nil {
		err = a.cut
	}
	if err == nil {
		err = body()
	}
	if err != nil {
		return a.fault(err)
	}
	return nil
}

func (a httpAnswer) fault(err error) error {
	return fmt.Errorf("broken HTTP %d answer %q: %w", a.status, a.body, err)
}
