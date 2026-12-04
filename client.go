package mailosaur

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultPollDelay = time.Second

type pollHooks struct {
	sleep func(time.Duration)
	now   func() time.Time
}

// MailosaurClient is the main entry point to the Mailosaur API. Construct an instance with
// your API key (or set the MAILOSAUR_API_KEY environment variable) via New, then use the
// operation service fields (Messages, Servers, Files, Devices, Analysis, Previews, Usage) to
// automate email and SMS testing.
type MailosaurClient struct {
	baseUrl    string
	apiKey     string
	userAgent  string
	httpClient *http.Client
	hooks      *pollHooks

	// Servers provides operations for creating and managing your Mailosaur inboxes (servers).
	Servers *ServersService
	// Messages provides operations for finding, retrieving, creating, and managing email and SMS messages.
	Messages *MessagesService
	// Analysis provides operations for analyzing email content and deliverability, including spam scoring.
	Analysis *AnalysisService
	// Files provides operations for downloading attachments, EML source, and email preview screenshots.
	Files *FilesService
	// Usage provides operations for inspecting account usage limits and recent transactional usage.
	Usage *UsageService
	// Devices provides operations for managing virtual security devices and retrieving their one-time passwords.
	Devices *DevicesService
	// Previews provides operations for discovering the email clients available for generating email previews.
	Previews *PreviewsService
}

type mailosaurError struct {
	Message          string
	ErrorType        string
	HttpStatusCode   int
	HttpResponseBody string
}

type ErrorDetail struct {
	Description string `json:"description"`
}

type Error struct {
	Field  string        `json:"field"`
	Detail []ErrorDetail `json:"detail"`
}

type ErrorResponse struct {
	Errors []Error `json:"errors"`
}

func (e *mailosaurError) Error() string {
	return e.Message
}

// New returns a new Mailosaur client. An API key may be passed as the optional argument;
// if omitted or empty, the MAILOSAUR_API_KEY environment variable is used instead. The
// client is configured with a default HTTP client with a one-minute timeout.
func New(apiKey ...string) *MailosaurClient {
	resolvedKey := ""
	if len(apiKey) > 0 && len(apiKey[0]) > 0 {
		resolvedKey = apiKey[0]
	} else {
		resolvedKey = os.Getenv("MAILOSAUR_API_KEY")
	}
	return NewWithClient(resolvedKey, &http.Client{Timeout: time.Minute})
}

// NewWithClient returns a new Mailosaur client that uses the supplied API key and HTTP
// client, allowing the underlying transport, timeouts, and proxies to be customized.
func NewWithClient(apiKey string, httpClient *http.Client) *MailosaurClient {
	c := &MailosaurClient{
		baseUrl:    "https://mailosaur.com/",
		apiKey:     apiKey,
		httpClient: httpClient,
		userAgent:  "mailosaur-go/2.0.0",
		hooks:      &pollHooks{sleep: time.Sleep, now: time.Now},
	}

	c.Servers = &ServersService{client: c}
	c.Messages = &MessagesService{client: c}
	c.Analysis = &AnalysisService{client: c}
	c.Files = &FilesService{client: c}
	c.Usage = &UsageService{client: c}
	c.Devices = &DevicesService{client: c}
	c.Previews = &PreviewsService{client: c}

	return c
}

func (c *MailosaurClient) httpRequest(method, path string, body interface{}) (*http.Request, error) {
	u := c.baseUrl + path

	var buf io.ReadWriter
	if body != nil {
		buf = new(bytes.Buffer)
		err := json.NewEncoder(buf).Encode(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequest(method, u, buf)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	return req, nil
}

func (c *MailosaurClient) executeRequestWithDelayHeader(result interface{}, method string, path string, body interface{}, expectedStatus int) (interface{}, string, error) {
	req, err := c.httpRequest(method, path, body)

	if err != nil {
		return result, "", err
	}

	req.SetBasicAuth(c.apiKey, "")
	resp, err := c.httpClient.Do(req)

	if err != nil {
		return result, "", err
	}

	defer resp.Body.Close()

	if resp.StatusCode != expectedStatus {
		err := &mailosaurError{}
		err.HttpStatusCode = resp.StatusCode

		var bodyBytes []byte
		if err.HttpStatusCode != 204 {
			bodyBytes, _ = io.ReadAll(resp.Body)
			err.HttpResponseBody = string(bodyBytes)
		}

		message := ""
		switch resp.StatusCode {
		case 400:
			var jsonResult ErrorResponse
			json.Unmarshal(bodyBytes, &jsonResult)
			for _, e := range jsonResult.Errors {
				message += fmt.Sprintf("(%s) %s\r\n", e.Field, e.Detail[0].Description)
			}
			err.Message = message
			err.ErrorType = "invalid_request"
		case 401:
			err.Message = "Authentication failed, check your API key."
			err.ErrorType = "authentication_error"
		case 403:
			err.Message = "Insufficient permission to perform that task."
			err.ErrorType = "permission_error"
		case 404:
			err.Message = "Not found, check input parameters."
			err.ErrorType = "invalid_request"
		case 410:
			err.Message = "Permanently expired or deleted."
			err.ErrorType = "gone"
		default:
			err.Message = "An API error occurred, see httpResponse for further information."
			err.ErrorType = "api_error"
		}

		return result, resp.Header.Get("x-ms-delay"), err
	}

	// If no result type is being marshalled, just return the bytes
	if result == nil {
		bodyBytes, err := io.ReadAll(resp.Body)
		return bodyBytes, resp.Header.Get("x-ms-delay"), err
	}

	err = json.NewDecoder(resp.Body).Decode(&result)

	return result, resp.Header.Get("x-ms-delay"), err
}

func (c *MailosaurClient) executeRequest(result interface{}, method string, path string, body interface{}, expectedStatus int) (interface{}, error) {
	result, _, err := c.executeRequestWithDelayHeader(result, method, path, body, expectedStatus)
	return result, err
}

func (c *MailosaurClient) HttpPost(result interface{}, path string, body interface{}) (interface{}, error) {
	return c.executeRequest(result, "POST", path, body, 200)
}

func (c *MailosaurClient) HttpGet(result interface{}, path string) (interface{}, error) {
	return c.executeRequest(result, "GET", path, nil, 200)
}

func (c *MailosaurClient) HttpPut(result interface{}, path string, body interface{}) (interface{}, error) {
	return c.executeRequest(result, "PUT", path, body, 200)
}

func (c *MailosaurClient) HttpDelete(path string) error {
	_, err := c.executeRequest(nil, "DELETE", path, nil, 204)
	return err
}

func buildPagePath(path string, page int, itemsPerPage int, receivedAfter time.Time, dir string) string {
	if page > 0 {
		path += "&page=" + fmt.Sprint(page)
	}

	if itemsPerPage > 0 {
		path += "&itemsPerPage=" + fmt.Sprint(itemsPerPage)
	}

	if !receivedAfter.IsZero() {
		path += "&receivedAfter=" + url.QueryEscape(receivedAfter.Format(time.RFC3339))
	}

	if len(dir) > 0 {
		path += "&dir=" + dir
	}

	return path
}

// pollDelay returns how long to wait before the next poll. The x-ms-delay header is a
// comma-separated list of milliseconds: the nth poll uses the nth value and the last value
// repeats. A missing header, or an entry that isn't only ASCII digits or is too large for a
// time.Duration, means one second.
func pollDelay(delayHeader string, pollCount int) time.Duration {
	if len(delayHeader) == 0 {
		return defaultPollDelay
	}

	values := strings.Split(delayHeader, ",")
	index := pollCount
	if index >= len(values) {
		index = len(values) - 1
	}

	value := strings.TrimSpace(values[index])
	if !isAsciiDigits(value) {
		return defaultPollDelay
	}

	ms, err := strconv.ParseInt(value, 10, 64)
	if err != nil || ms > math.MaxInt64/int64(time.Millisecond) {
		return defaultPollDelay
	}

	return time.Duration(ms) * time.Millisecond
}

func isAsciiDigits(value string) bool {
	if len(value) == 0 {
		return false
	}

	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}

	return true
}
