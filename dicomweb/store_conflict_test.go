package dicomweb

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// storeAgainst stores one synthetic instance on an origin that answers every request
// with status and body, and returns what Client.Store returned.
func storeAgainst(t *testing.T, status int, body string) (*StoreResponse, error) {
	t.Helper()
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/dicom+json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(hs.Close)
	c, err := NewClient(hs.URL, WithHTTPClient(hs.Client()))
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c.Store(t.Context(), sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.5"))
}

// An origin can answer 409 or 202 with a body that is not a PS3.18 store response, for
// example a JSON error object or nothing. The HTTP status is the only signal then, and
// the caller must still get it through the typed store error.
func TestStoreKeepsStatusWhenFailureBodyIsNotAStoreResponse(t *testing.T) {
	bodies := map[string]string{
		"JSON error object": `{"error":{"code":409,"message":"already exists","status":"ALREADY_EXISTS"}}`,
		"empty body":        ``,
		"plain text":        `conflict`,
	}
	for _, status := range []int{http.StatusConflict, http.StatusAccepted} {
		for name, body := range bodies {
			resp, err := storeAgainst(t, status, body)
			se, ok := errors.AsType[*StoreError](err)
			if !ok {
				t.Errorf("HTTP %d, %s: error = %v, want a *StoreError", status, name, err)
				continue
			}
			if se.Status != status || se.Accepted != 0 || len(se.Failed) != 0 {
				t.Errorf("HTTP %d, %s: StoreError = %+v, want only Status %d", status, name, se, status)
			}
			if resp != nil {
				t.Errorf("HTTP %d, %s: got a store response from a body that is not one", status, name)
			}
		}
	}
}

// acceptedCount matches an accepted count printed in a store error.
var acceptedCount = regexp.MustCompile(`accepted \d`)

// When the origin reports no accepted and no failed instance, the error text must not
// state an accepted count it was never given, and must not echo the response body.
func TestStoreErrorDoesNotReportAnUnknownAcceptedCount(t *testing.T) {
	const marker = "BODY-MARKER-must-not-appear"
	for _, status := range []int{http.StatusAccepted, http.StatusConflict} {
		for name, body := range map[string]string{"plain text": marker, "empty body": ``, "sparse store response": `{}`} {
			_, err := storeAgainst(t, status, body)
			if _, ok := errors.AsType[*StoreError](err); !ok {
				t.Fatalf("HTTP %d, %s: error = %v, want a *StoreError", status, name, err)
			}
			msg := err.Error()
			if acceptedCount.MatchString(msg) {
				t.Errorf("HTTP %d, %s: error %q states an accepted count the origin did not report", status, name, msg)
			}
			if !strings.Contains(msg, strconv.Itoa(status)) {
				t.Errorf("HTTP %d, %s: error %q does not carry the HTTP status", status, name, msg)
			}
			if strings.Contains(msg, marker) {
				t.Errorf("HTTP %d, %s: error %q echoes the response body", status, name, msg)
			}
		}
	}
}

// A reported accepted count is still printed when no per-instance failure is listed.
func TestStoreErrorReportsAKnownAcceptedCount(t *testing.T) {
	msg := (&StoreError{Status: http.StatusAccepted, Accepted: 2}).Error()
	if !strings.Contains(msg, "accepted 2") {
		t.Errorf("error %q does not report the accepted count", msg)
	}
}

// A store response that names the failed instance still yields the response and the
// per-instance reason.
func TestStoreConflictWithStoreResponseKeepsFailedInstances(t *testing.T) {
	body := `{"00081198":{"vr":"SQ","Value":[{"00081150":{"vr":"UI","Value":["1.2.840.10008.5.1.4.1.1.4"]},` +
		`"00081155":{"vr":"UI","Value":["1.2.3.4.5"]},"00081197":{"vr":"US","Value":[272]}}]}}`
	resp, err := storeAgainst(t, http.StatusConflict, body)
	se, ok := errors.AsType[*StoreError](err)
	if !ok || resp == nil {
		t.Fatalf("resp = %v, error = %v; want a response and a *StoreError", resp, err)
	}
	if se.Status != http.StatusConflict || len(se.Failed) != 1 || se.Failed[0].FailureReason != 272 {
		t.Errorf("StoreError = %+v, want Status 409 and one failed instance with reason 272", se)
	}
}

// A 200 says every instance was stored. A body that cannot confirm it is not a
// success, and it is not a store failure reported by the origin either.
func TestStoreSuccessStatusWithUnreadableBodyIsNotAStoreError(t *testing.T) {
	resp, err := storeAgainst(t, http.StatusOK, `not a store response`)
	if err == nil || resp != nil {
		t.Fatalf("resp = %v, error = %v; want no response and an error", resp, err)
	}
	if _, ok := errors.AsType[*StoreError](err); ok {
		t.Errorf("error is a *StoreError for a 200 response: %v", err)
	}
}

// storeWith stores one synthetic instance on an origin served by handler, with the
// given client options, and returns what Client.Store returned.
func storeWith(t *testing.T, handler http.HandlerFunc, opts ...ClientOption) (*StoreResponse, error) {
	t.Helper()
	hs := httptest.NewServer(handler)
	t.Cleanup(hs.Close)
	c, err := NewClient(hs.URL, append([]ClientOption{WithHTTPClient(hs.Client())}, opts...)...)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c.Store(t.Context(), sampleInstance("1.2.3", "1.2.3.4", "1.2.3.4.5"))
}

// A 409 body larger than the response cap is not read in full, so it is not known to be
// anything but too large: the caller gets the limit error, not a store error.
func TestStoreConflictBodyOverCapReturnsLimitError(t *testing.T) {
	resp, err := storeWith(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":409,"message":"already exists, and a long explanation"}}`))
	}, WithMaxResponseBytes(16))
	if resp != nil {
		t.Errorf("got a store response from a body over the cap")
	}
	if !errors.Is(err, ErrLimitExceeded) {
		t.Errorf("error = %v, want ErrLimitExceeded", err)
	}
	if _, ok := errors.AsType[*StoreError](err); ok {
		t.Errorf("error is a *StoreError for a body over the cap: %v", err)
	}
}

// A 409 body that ends before its declared end was not received in full, so the caller
// gets the read error, not a store error built from a partial body.
func TestStoreConflictTruncatedBodyReturnsReadError(t *testing.T) {
	const partial = `{"error":{"code":409,`
	handlers := map[string]http.HandlerFunc{
		"Content-Length longer than the body": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", strconv.Itoa(len(partial)+64))
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(partial))
		},
		"connection closed mid chunked body": func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			conn, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Errorf("hijack: %v", err)
				return
			}
			defer func() { _ = conn.Close() }()
			_, _ = buf.WriteString("HTTP/1.1 409 Conflict\r\nContent-Type: application/json\r\n" +
				"Transfer-Encoding: chunked\r\n\r\n" + strconv.FormatInt(int64(len(partial)), 16) + "\r\n" + partial + "\r\n")
			_ = buf.Flush()
		},
	}
	for name, handler := range handlers {
		resp, err := storeWith(t, handler)
		if resp != nil {
			t.Errorf("%s: got a store response from a truncated body", name)
		}
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: error = %v, want io.ErrUnexpectedEOF", name, err)
		}
		if _, ok := errors.AsType[*StoreError](err); ok {
			t.Errorf("%s: error is a *StoreError for a truncated body: %v", name, err)
		}
	}
}
