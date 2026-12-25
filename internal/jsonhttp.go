// Package internal holds the small JSON client shared by the API packages.
package internal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const maxBody = 16 << 20

// StatusError is an answer outside 2xx. Message is the service's own text.
type StatusError struct {
	Service string
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("%s answered with status %d", e.Service, e.Status)
	}
	return fmt.Sprintf("%s answered with status %d: %s", e.Service, e.Status, e.Message)
}

// Refused reports whether err means the service understood the request and
// said no, so that sending it again unchanged can't help.
func Refused(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	switch se.Status {
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// Client calls one JSON service.
type Client struct {
	Service string // name used in errors
	BaseURL string
	Header  http.Header
	HTTP    *http.Client
}

// NewClient returns a client for baseURL. header is sent on every call. It is
// never sent to another host, because redirects are not followed.
func NewClient(service, baseURL string, header http.Header) *Client {
	return &Client{
		Service: service,
		BaseURL: NormalizeURL(baseURL),
		Header:  header,
		HTTP: &http.Client{
			Timeout:       45 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// With returns a client that sends one more header.
func (c *Client) With(name, value string) *Client {
	next := *c
	next.Header = c.Header.Clone()
	next.Header.Set(name, value)
	return &next
}

// NormalizeURL trims an address an administrator typed and adds http:// when
// it has no scheme.
func NormalizeURL(raw string) string {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw != "" && !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	return raw
}

// Do sends body as JSON and decodes the answer into out. Either may be nil.
// It returns the HTTP status of a 2xx answer.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) (int, error) {
	address := c.BaseURL + path
	if len(query) > 0 {
		address += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, err
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return 0, fmt.Errorf("the %s address isn't valid", c.Service)
	}
	for name, values := range c.Header {
		req.Header[name] = values
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("couldn't reach %s: %w", c.Service, unwrapURLError(err))
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return 0, fmt.Errorf("couldn't read the answer from %s: %w", c.Service, err)
	}
	if len(data) > maxBody {
		return 0, fmt.Errorf("the answer from %s is too large", c.Service)
	}
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return 0, &StatusError{Service: c.Service, Status: res.StatusCode, Message: errorText(data)}
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return 0, fmt.Errorf("%s sent an answer that isn't the expected JSON; check its address", c.Service)
		}
	}
	return res.StatusCode, nil
}

// unwrapURLError drops the address from an http.Client error, since the text
// can end up on a page.
func unwrapURLError(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// errorText finds the message in the error shapes Chaptarr and Silo use: an
// object with message, detail or title, or a list of validation errors.
func errorText(data []byte) string {
	type problem struct {
		Message      string `json:"message"`
		ErrorMessage string `json:"errorMessage"`
		Detail       string `json:"detail"`
		Title        string `json:"title"`
	}
	text := func(p problem) string {
		for _, s := range []string{p.ErrorMessage, p.Detail, p.Message, p.Title} {
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
		return ""
	}
	var one problem
	if json.Unmarshal(data, &one) == nil {
		return clip(text(one))
	}
	var many []problem
	if json.Unmarshal(data, &many) == nil {
		var parts []string
		for _, p := range many {
			if s := text(p); s != "" {
				parts = append(parts, s)
			}
		}
		return clip(strings.Join(parts, " "))
	}
	return ""
}

func clip(s string) string {
	if r := []rune(s); len(r) > 300 {
		return string(r[:300]) + "…"
	}
	return s
}

// Sentence turns an error into text for a page: a capital letter first and one
// full stop at the end.
func Sentence(err error) string {
	text := strings.TrimSpace(err.Error())
	if text == "" {
		return ""
	}
	return strings.ToUpper(text[:1]) + strings.TrimRight(text[1:], ".") + "."
}
