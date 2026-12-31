package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSlack_PostsExpectedBody(t *testing.T) {
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(b)
		body = string(b)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	err := NewSlack(srv.URL, srv.Client()).Send(context.Background(), Message{Severity: "warning", Summary: "bad", At: time.Unix(0, 0)})
	require.NoError(t, err)
	require.Contains(t, body, "WARNING bad")
	require.Contains(t, body, "blocks")
}

func TestWebhook_PostsJSON(t *testing.T) {
	var contentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		contentType = r.Header.Get("Content-Type")
		w.WriteHeader(204)
	}))
	defer srv.Close()
	require.NoError(t, NewWebhook(srv.URL, srv.Client()).Send(context.Background(), Message{RuleID: "r"}))
	require.Equal(t, "application/json", contentType)
}

func TestChannelsExposeStableNames(t *testing.T) {
	require.Equal(t, "slack", NewSlack("", nil).Name())
	require.Equal(t, "webhook", NewWebhook("", nil).Name())
}

func TestRetry_NoRetryOn4xx(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(400) }))
	defer srv.Close()
	require.Error(t, NewWebhook(srv.URL, srv.Client()).Send(context.Background(), Message{}))
	require.Equal(t, int32(1), calls.Load())
}

// A webhook asks for a pause with 429: the message is sent again after it. An
// accepted message is not, even when the rest of the answer is lost.
func TestRetry_RateLimitAndLostAnswer(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Length", "10")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	srv.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer srv.Close()
	require.NoError(t, NewWebhook(srv.URL, srv.Client()).Send(context.Background(), Message{}))
	require.Equal(t, int32(2), calls.Load())

	require.Equal(t, 7*time.Second, retryAfter(" 7"))
	require.Equal(t, 20*time.Second, retryAfter("3600"))
	require.Zero(t, retryAfter("Wed, 21 Oct 2026 07:28:00 GMT"))
	require.Zero(t, retryAfter("-1"))
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

// net/http quotes the address of a failed request, with its password replaced:
// neither form may stay in the error.
func TestError_DoesNotContainWebhookURL(t *testing.T) {
	for _, address := range []string{"https://hooks.slack.com/services/s3cret", "https://user:pa55@hooks.example/token/s3cret"} {
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		err := sendJSON(ctx, &http.Client{Transport: failingTransport{}}, address, []byte(`{}`))
		cancel()
		require.ErrorContains(t, err, "connection refused")
		require.NotContains(t, err.Error(), "s3cret")
		require.NotContains(t, err.Error(), "pa55")
		require.NotContains(t, err.Error(), "user")
	}
}

// NOTIF-TEST-001: the console's test message (Phase "test") reaches Slack and
// Google Chat without the context line, whose fields it leaves empty; an alert
// keeps it.
func TestNOTIFTEST001_TestMessageHasNoContextLine(t *testing.T) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	test := Message{RuleID: "pglens.test", Phase: "test", Severity: "info", Summary: "pglens test notification", At: time.Unix(0, 0)}
	alert := Message{RuleID: "r", Phase: "firing", Severity: "warning", Summary: "bad", Cluster: "c1", At: time.Unix(0, 0)}
	for _, c := range []Channel{NewSlack(srv.URL, srv.Client()), NewGoogleChat(srv.URL, srv.Client())} {
		require.NoError(t, c.Send(context.Background(), test), c.Name())
		require.NoError(t, c.Send(context.Background(), alert), c.Name())
	}
	require.Len(t, bodies, 4)
	for i, body := range bodies {
		if i%2 == 0 {
			require.Contains(t, body, "INFO pglens test notification", i)
			require.NotContains(t, body, "cluster=", i)
			require.NotContains(t, body, `"context"`, i)
		} else {
			require.Contains(t, body, "cluster=c1", i)
		}
	}
	var slackTest struct {
		Blocks []map[string]any `json:"blocks"`
	}
	require.NoError(t, json.Unmarshal([]byte(bodies[0]), &slackTest))
	require.Len(t, slackTest.Blocks, 1)
	require.JSONEq(t, `{"text":"INFO pglens test notification"}`, bodies[2])
}
