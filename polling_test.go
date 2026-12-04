package mailosaur

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

type stubResponse struct {
	status      int
	delayHeader string
	body        string
}

type stubTransport struct {
	mu        sync.Mutex
	requests  []time.Time
	responses []stubResponse
}

func (s *stubTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}

	s.mu.Lock()
	n := len(s.requests)
	s.requests = append(s.requests, time.Now())
	s.mu.Unlock()

	r := s.responses[len(s.responses)-1]
	if n < len(s.responses) {
		r = s.responses[n]
	}

	header := http.Header{}
	if len(r.delayHeader) != 0 {
		header.Set("x-ms-delay", r.delayHeader)
	}

	return &http.Response{
		StatusCode: r.status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Request:    req,
	}, nil
}

func (s *stubTransport) gaps() []time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()

	var gaps []time.Duration
	for i := 1; i < len(s.requests); i++ {
		gaps = append(gaps, s.requests[i].Sub(s.requests[i-1]))
	}
	return gaps
}

func assertGaps(t *testing.T, gaps []time.Duration, want time.Duration) {
	for _, gap := range gaps {
		assert.True(t, gap >= want, "waited %v, want at least %v", gap, want)
		assert.True(t, gap < want+500*time.Millisecond, "waited %v, want about %v", gap, want)
	}
}

func TestPollDelay(t *testing.T) {
	cases := []struct {
		header    string
		pollCount int
		want      time.Duration
	}{
		{"", 0, time.Second},
		{"", 4, time.Second},
		{"0", 0, time.Second},
		{"500", 0, time.Second},
		{"999", 0, time.Second},
		{"1000", 0, time.Second},
		{"1500", 0, 1500 * time.Millisecond},
		{"1500", 3, 1500 * time.Millisecond},
		{"500, 1500,3000", 0, time.Second},
		{"500, 1500,3000", 1, 1500 * time.Millisecond},
		{"500, 1500,3000", 2, 3 * time.Second},
		{"500, 1500,3000", 7, 3 * time.Second},
		{"invalid", 0, time.Second},
	}

	for _, c := range cases {
		assert.Equal(t, c.want, pollDelay(c.header, c.pollCount), "header %q, poll %d", c.header, c.pollCount)
	}
}

func TestSearchPolling(t *testing.T) {
	cases := []struct {
		name        string
		delayHeader string
		timeout     int
		wantPolls   int
		wantGap     time.Duration
	}{
		{"no header waits 1s", "", 2, 2, time.Second},
		{"500ms waits 1s", "500", 3, 3, time.Second},
		{"1500ms waits 1.5s", "1500", 4, 3, 1500 * time.Millisecond},
	}

	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			stub := &stubTransport{responses: []stubResponse{{200, c.delayHeader, `{"items":[]}`}}}
			client := NewWithClient("", &http.Client{Transport: stub})

			start := time.Now()
			_, err := client.Messages.Search(&MessageSearchParams{
				Server:  "stub",
				Timeout: c.timeout,
			}, &SearchCriteria{
				SentTo: "someone@stub.mailosaur.net",
			})
			elapsed := time.Since(start)

			if assert.Error(t, err) {
				assert.Equal(t, "search_timeout", err.(*mailosaurError).ErrorType)
			}
			assert.True(t, elapsed < time.Duration(c.timeout)*time.Second, "took %v, timeout %ds", elapsed, c.timeout)
			assert.Len(t, stub.requests, c.wantPolls)
			assertGaps(t, stub.gaps(), c.wantGap)
		})
	}
}

func TestGetPreviewPolling(t *testing.T) {
	stub := &stubTransport{responses: []stubResponse{
		{202, "", ""},
		{200, "", "image"},
	}}
	client := NewWithClient("", &http.Client{Transport: stub})

	result, err := client.Files.GetPreview("stub")

	assert.NoError(t, err)
	assert.Equal(t, []byte("image"), result)
	assert.Len(t, stub.requests, 2)
	assertGaps(t, stub.gaps(), time.Second)
}
