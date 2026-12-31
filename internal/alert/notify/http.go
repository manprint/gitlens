package notify

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

func sendJSON(ctx context.Context, client *http.Client, address string, body []byte) error {
	if client == nil {
		client = http.DefaultClient
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var last error
	var wait time.Duration
	for attempt := 1; attempt <= 3; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		attemptCtx, attemptCancel := context.WithTimeout(ctx, 10*time.Second)
		req, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, address, bytes.NewReader(body))
		if err == nil {
			req.Header.Set("Content-Type", "application/json")
		}
		var resp *http.Response
		if err == nil {
			resp, err = client.Do(req)
		}
		if err == nil {
			data, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
			_ = resp.Body.Close()
			attemptCancel()
			// The status alone says the message was taken: sending it again
			// because the rest of the answer was lost would deliver it twice.
			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				return nil
			}
			err = fmt.Errorf("notification to [redacted webhook] returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return redactError(err, address)
			}
			wait = retryAfter(resp.Header.Get("Retry-After"))
		} else {
			attemptCancel()
		}
		last = redactError(err, address)
		if attempt < 3 {
			if err := sleepBackoff(ctx, max(time.Duration(attempt*attempt)*time.Second, wait)); err != nil {
				return last
			}
		}
	}
	return last
}

// retryAfter is the wait in seconds a 429 or 5xx answer asks for, at most 20 s:
// the send as a whole ends after 45. Any other form of the header is 0.
func retryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	if err != nil || seconds < 0 {
		return 0
	}
	return time.Duration(min(seconds, 20)) * time.Second
}

// RedactError is redactError for the callers outside this package: the
// console's test send passes a channel's error through it before the error
// reaches a response or the log (11.5a, I-10).
func RedactError(err error, address string) error {
	return redactError(err, address)
}

func redactError(err error, address string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if address != "" {
		msg = strings.ReplaceAll(msg, address, "[redacted webhook]")
		// net/http quotes the address with its password replaced by ***, and
		// url.Redacted by xxxxx.
		if u, parseErr := url.Parse(address); parseErr == nil && u.User != nil {
			quoted := strings.Replace(u.String(), u.User.String()+"@", u.User.Username()+":***@", 1)
			for _, form := range []string{u.String(), u.Redacted(), quoted} {
				msg = strings.ReplaceAll(msg, form, "[redacted webhook]")
			}
		}
	}
	for _, host := range []string{"hooks.slack.com/", "chat.googleapis.com/", "webhook.office.com/", "logic.azure.com", "api.powerplatform.com"} {
		msg = redactHost(msg, host)
	}
	return fmt.Errorf("%s", msg)
}

// redactHost replaces every path following host, up to whitespace, a quote or a
// closing parenthesis, so webhook paths and their key/token query never leak.
func redactHost(msg, host string) string {
	var b strings.Builder
	for {
		i := strings.Index(msg, host)
		if i < 0 {
			b.WriteString(msg)
			return b.String()
		}
		rest := msg[i+len(host):]
		end := strings.IndexAny(rest, " \t\r\n\"')")
		if end < 0 {
			end = len(rest)
		}
		b.WriteString(msg[:i] + host + "[redacted]")
		msg = rest[end:]
	}
}

func sleepBackoff(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
