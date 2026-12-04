package mailosaur

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

const maxStubRequests = 20

const previewImage = "\x89PNG\r\n\x1a\n"

type stubResponse struct {
	status      int
	delayHeader string
	body        string
}

type stubTransport struct {
	t         *testing.T
	responses []stubResponse
	requests  int
}

func (s *stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}

	s.requests++
	if s.requests > maxStubRequests {
		s.t.Errorf("received more than %d requests, so polling did not stop at the timeout", maxStubRequests)
		return nil, errors.New("request cap exceeded")
	}

	index := s.requests - 1
	if index >= len(s.responses) {
		index = len(s.responses) - 1
	}
	response := s.responses[index]

	header := http.Header{}
	if len(response.delayHeader) > 0 {
		header.Set("x-ms-delay", response.delayHeader)
	}

	return &http.Response{
		StatusCode: response.status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(response.body)),
		Request:    req,
	}, nil
}

type fakeClock struct {
	current time.Time
	waits   []int64
}

func (c *fakeClock) now() time.Time {
	return c.current
}

func (c *fakeClock) sleep(d time.Duration) {
	c.waits = append(c.waits, d.Milliseconds())
	c.current = c.current.Add(d)
}

func newPollingClient(t *testing.T, responses []stubResponse) (*MailosaurClient, *stubTransport, *fakeClock) {
	transport := &stubTransport{t: t, responses: responses}
	clock := &fakeClock{current: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}

	client := NewWithClient("placeholder-api-key", &http.Client{Transport: transport})
	client.hooks = &pollHooks{sleep: clock.sleep, now: clock.now}

	return client, transport, clock
}

func responses(first []stubResponse, rest ...stubResponse) []stubResponse {
	return append(first, rest...)
}

func repeat(response stubResponse, count int) []stubResponse {
	result := []stubResponse{}
	for i := 0; i < count; i++ {
		result = append(result, response)
	}
	return result
}

func searchEmpty(delayHeader string) stubResponse {
	return stubResponse{status: 200, delayHeader: delayHeader, body: `{"items":[]}`}
}

func searchMatch(delayHeader string) stubResponse {
	return stubResponse{status: 200, delayHeader: delayHeader, body: `{"items":[{"id":"match"}]}`}
}

func previewPending(delayHeader string) stubResponse {
	return stubResponse{status: 202, delayHeader: delayHeader}
}

func previewReady(delayHeader string) stubResponse {
	return stubResponse{status: 200, delayHeader: delayHeader, body: previewImage}
}

func errorTypeOf(err error) string {
	if mailosaurErr, ok := err.(*mailosaurError); ok {
		return mailosaurErr.ErrorType
	}
	return err.Error()
}

type searchOutcome struct {
	ids       []string
	errorType string
}

func searchOutcomeOf(result *MessageListResult, err error) searchOutcome {
	if err != nil {
		return searchOutcome{errorType: errorTypeOf(err)}
	}

	ids := []string{}
	for _, item := range result.Items {
		ids = append(ids, item.Id)
	}
	return searchOutcome{ids: ids}
}

type previewOutcome struct {
	bytes     string
	errorType string
}

func previewOutcomeOf(result []byte, err error) previewOutcome {
	if err != nil {
		return previewOutcome{errorType: errorTypeOf(err)}
	}
	return previewOutcome{bytes: string(result)}
}

func TestSearchPolling(t *testing.T) {
	errorOnTimeoutFalse := false
	matched := searchOutcome{ids: []string{"match"}}
	noItems := searchOutcome{ids: []string{}}
	timedOut := searchOutcome{errorType: "search_timeout"}

	tests := []struct {
		name           string
		timeout        int
		errorOnTimeout *bool
		responses      []stubResponse
		waits          []int64
		requests       int
		outcome        searchOutcome
	}{
		{
			name:      "search waits 1000 ms when there is no delay header",
			timeout:   60,
			responses: []stubResponse{searchEmpty(""), searchMatch("")},
			waits:     []int64{1000},
			requests:  2,
			outcome:   matched,
		},
		{
			name:      "search waits a sub-second delay as given",
			timeout:   60,
			responses: []stubResponse{searchEmpty("500"), searchMatch("500")},
			waits:     []int64{500},
			requests:  2,
			outcome:   matched,
		},
		{
			name:      "search waits a delay over one second as given",
			timeout:   60,
			responses: []stubResponse{searchEmpty("1500"), searchMatch("1500")},
			waits:     []int64{1500},
			requests:  2,
			outcome:   matched,
		},
		{
			name:      "search uses each listed delay in turn, then repeats the last",
			timeout:   60,
			responses: responses(repeat(searchEmpty("1000,2000,3000"), 4), searchMatch("1000,2000,3000")),
			waits:     []int64{1000, 2000, 3000, 3000},
			requests:  5,
			outcome:   matched,
		},
		{
			name:           "search stops before a wait that would pass the timeout",
			timeout:        5,
			errorOnTimeout: &errorOnTimeoutFalse,
			responses:      []stubResponse{searchEmpty("1000,2000,3000")},
			waits:          []int64{1000, 2000},
			requests:       3,
			outcome:        noItems,
		},
		{
			name:      "search throws a timeout error when nothing matches in time",
			timeout:   5,
			responses: []stubResponse{searchEmpty("1000,2000,3000")},
			waits:     []int64{1000, 2000},
			requests:  3,
			outcome:   timedOut,
		},
		{
			name:      "search treats a delay that is not a number as 1000 ms",
			timeout:   60,
			responses: responses(repeat(searchEmpty("abc,,+500,-500,1500"), 5), searchMatch("abc,,+500,-500,1500")),
			waits:     []int64{1000, 1000, 1000, 1000, 1500},
			requests:  6,
			outcome:   matched,
		},
		{
			name:           "search still waits when the wait ends exactly at the timeout",
			timeout:        6,
			errorOnTimeout: &errorOnTimeoutFalse,
			responses:      []stubResponse{searchEmpty("1000,2000,3000")},
			waits:          []int64{1000, 2000, 3000},
			requests:       4,
			outcome:        noItems,
		},
		{
			name:           "search measures elapsed time in milliseconds",
			timeout:        2,
			errorOnTimeout: &errorOnTimeoutFalse,
			responses:      []stubResponse{searchEmpty("700,1500")},
			waits:          []int64{700},
			requests:       2,
			outcome:        noItems,
		},
		{
			name:      "search reads the delay from the latest response",
			timeout:   60,
			responses: []stubResponse{searchEmpty("500"), searchEmpty("1500"), searchMatch("")},
			waits:     []int64{500, 1500},
			requests:  3,
			outcome:   matched,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, transport, clock := newPollingClient(t, test.responses)
			params := &MessageSearchParams{
				Server:         "server-id",
				Timeout:        test.timeout,
				ErrorOnTimeout: test.errorOnTimeout,
			}

			result, err := client.Messages.Search(params, &SearchCriteria{SentTo: "someone@example.com"})

			assert.Equal(t, test.waits, clock.waits)
			assert.Equal(t, test.requests, transport.requests)
			assert.Equal(t, test.outcome, searchOutcomeOf(result, err))
		})
	}
}

func TestPreviewPolling(t *testing.T) {
	ready := previewOutcome{bytes: previewImage}
	timedOut := previewOutcome{errorType: "preview_timeout"}

	tests := []struct {
		name      string
		responses []stubResponse
		waits     []int64
		requests  int
		outcome   previewOutcome
	}{
		{
			name:      "preview waits 1000 ms when there is no delay header",
			responses: []stubResponse{previewPending(""), previewReady("")},
			waits:     []int64{1000},
			requests:  2,
			outcome:   ready,
		},
		{
			name:      "preview waits a sub-second delay as given",
			responses: []stubResponse{previewPending("500"), previewReady("500")},
			waits:     []int64{500},
			requests:  2,
			outcome:   ready,
		},
		{
			name:      "preview waits a delay over one second as given",
			responses: []stubResponse{previewPending("1500"), previewReady("1500")},
			waits:     []int64{1500},
			requests:  2,
			outcome:   ready,
		},
		{
			name:      "preview uses each listed delay in turn, then repeats the last",
			responses: responses(repeat(previewPending("1000,2000,3000"), 4), previewReady("1000,2000,3000")),
			waits:     []int64{1000, 2000, 3000, 3000},
			requests:  5,
			outcome:   ready,
		},
		{
			name:      "preview treats a delay that is not a number as 1000 ms",
			responses: responses(repeat(previewPending("abc,,+500,-500,1500"), 5), previewReady("abc,,+500,-500,1500")),
			waits:     []int64{1000, 1000, 1000, 1000, 1500},
			requests:  6,
			outcome:   ready,
		},
		{
			name:      "preview throws a timeout error when the preview is not ready in time",
			responses: []stubResponse{previewPending("60000")},
			waits:     []int64{60000, 60000},
			requests:  3,
			outcome:   timedOut,
		},
		{
			name:      "preview measures elapsed time in milliseconds",
			responses: []stubResponse{previewPending("60700,59500")},
			waits:     []int64{60700},
			requests:  2,
			outcome:   timedOut,
		},
		{
			name:      "preview reads the delay from the latest response",
			responses: []stubResponse{previewPending("500"), previewPending("1500"), previewReady("")},
			waits:     []int64{500, 1500},
			requests:  3,
			outcome:   ready,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, transport, clock := newPollingClient(t, test.responses)

			result, err := client.Files.GetPreview("preview-id")

			assert.Equal(t, test.waits, clock.waits)
			assert.Equal(t, test.requests, transport.requests)
			assert.Equal(t, test.outcome, previewOutcomeOf(result, err))
		})
	}
}
