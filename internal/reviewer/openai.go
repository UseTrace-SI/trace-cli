package reviewer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// MaxChatResponseBytes bounds what is read from an OpenAI-compatible
// endpoint, so a misbehaving server cannot exhaust memory.
const MaxChatResponseBytes = 1 << 20

// ChatEndpoint turns an OpenAI-compatible base URL into the chat-completions
// endpoint. A URL without a path gets `/v1/chat/completions` (Ollama's
// OpenAI-compatible API), a URL already ending in `/chat/completions` is
// kept, and any other path gets `/chat/completions` appended. Userinfo,
// query strings and fragments are rejected: the endpoint is explicit.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

func ChatEndpoint(base string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(base))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid OpenAI-compatible base URL: use an http(s) URL without userinfo, query or fragment")
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) {
		return "", fmt.Errorf("invalid OpenAI-compatible base URL: non-loopback endpoints must use https://")
	}
	path := strings.TrimRight(u.Path, "/")
	switch {
	case path == "":
		path = "/v1/chat/completions"
	case strings.HasSuffix(path, "/chat/completions"):
	default:
		path += "/chat/completions"
	}
	u.Path, u.RawPath = path, ""
	return u.String(), nil
}

var sharedDefaultClient = &http.Client{
	Transport: &http.Transport{Proxy: nil},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// DefaultClient is a direct HTTP client: it ignores proxy environment
// variables and never follows a redirect, so a request goes only to the
// endpoint Trace was given.
func DefaultClient() *http.Client {
	return sharedDefaultClient
}

// OpenAI talks to one OpenAI-compatible chat-completions endpoint.
type OpenAI struct {
	Endpoint string
	Model    string
	Client   *http.Client
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Stream      bool          `json:"stream"`
	Temperature float64       `json:"temperature"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Text string `json:"text"`
	} `json:"choices"`
}

// Review sends one prompt and returns the first choice's text. Errors carry
// only the HTTP status or a decoding reason, never the endpoint's body, which
// may echo secrets.
func (o OpenAI) Review(ctx context.Context, prompt string) (string, error) {
	body, err := json.Marshal(chatRequest{
		Model:       o.Model,
		Messages:    []chatMessage{{Role: "user", Content: prompt}},
		Stream:      false,
		Temperature: 0,
	})
	if err != nil {
		return "", fmt.Errorf("encoding OpenAI-compatible request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.Endpoint, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("building OpenAI-compatible request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := o.Client
	if client == nil {
		client = DefaultClient()
	}
	resp, err := client.Do(req)
	if err != nil {
		// Do not echo the URL: a user-supplied endpoint may embed a token.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("calling the OpenAI-compatible endpoint: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxChatResponseBytes+1))
	if err != nil {
		return "", fmt.Errorf("reading the OpenAI-compatible response: %w", err)
	}
	if len(data) > MaxChatResponseBytes {
		return "", fmt.Errorf("OpenAI-compatible response exceeds %d bytes", MaxChatResponseBytes)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenAI-compatible endpoint returned HTTP %s", resp.Status)
	}
	var out chatResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("decoding the OpenAI-compatible response: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", fmt.Errorf("OpenAI-compatible response has no choices")
	}
	if out.Choices[0].Message.Content != "" {
		return out.Choices[0].Message.Content, nil
	}
	return out.Choices[0].Text, nil
}
