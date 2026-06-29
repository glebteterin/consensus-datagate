// Package mattermost is a minimal Mattermost client for a bot: it streams
// incoming posts over the WebSocket API and performs the handful of REST calls
// the jira-bot agent needs (identify self, reply in thread, read a thread).
//
// It is intentionally thin (gorilla/websocket + net/http) rather than depending
// on the full Mattermost server module.
package mattermost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Post is a trimmed Mattermost post.
type Post struct {
	ID          string
	ChannelID   string
	RootID      string // thread root; empty for a root post
	UserID      string // author
	Message     string
	ChannelType string // "D" = direct message, "O"/"P" = channels
}

// ThreadID returns the id to reply under so the response stays in-thread.
func (p Post) ThreadID() string {
	if p.RootID != "" {
		return p.RootID
	}
	return p.ID
}

// Client is the subset of Mattermost behaviour the agent depends on.
type Client interface {
	// GetMe returns the authenticated bot's user id.
	GetMe(ctx context.Context) (string, error)
	// Events streams incoming posts until ctx is cancelled; it reconnects on drop.
	Events(ctx context.Context) <-chan Post
	// CreatePost posts message into channelID, threaded under rootID (rootID may be "").
	CreatePost(ctx context.Context, channelID, rootID, message string) error
	// GetThread returns the messages of a thread (oldest first).
	GetThread(ctx context.Context, rootID string) ([]Post, error)
}

type client struct {
	baseURL string // https host, no trailing slash
	token   string
	http    *http.Client
}

// New builds a Mattermost client. baseURL is the https server URL.
func New(baseURL, token string) Client {
	return &client{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *client) restReq(ctx context.Context, method, path string, reqBody, out any) error {
	var body io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("%s %s: mattermost returned %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *client) GetMe(ctx context.Context) (string, error) {
	var u struct {
		ID string `json:"id"`
	}
	if err := c.restReq(ctx, http.MethodGet, "/api/v4/users/me", nil, &u); err != nil {
		return "", err
	}
	return u.ID, nil
}

func (c *client) CreatePost(ctx context.Context, channelID, rootID, message string) error {
	body := map[string]any{"channel_id": channelID, "message": message}
	if rootID != "" {
		body["root_id"] = rootID
	}
	return c.restReq(ctx, http.MethodPost, "/api/v4/posts", body, nil)
}

func (c *client) GetThread(ctx context.Context, rootID string) ([]Post, error) {
	var resp postList
	if err := c.restReq(ctx, http.MethodGet, "/api/v4/posts/"+rootID+"/thread", nil, &resp); err != nil {
		return nil, err
	}
	posts := make([]Post, 0, len(resp.Order))
	for _, id := range resp.Order {
		if p, ok := resp.Posts[id]; ok {
			posts = append(posts, p.toPost(""))
		}
	}
	return posts, nil
}

type postList struct {
	Order []string           `json:"order"`
	Posts map[string]apiPost `json:"posts"`
}

type apiPost struct {
	ID        string `json:"id"`
	ChannelID string `json:"channel_id"`
	RootID    string `json:"root_id"`
	UserID    string `json:"user_id"`
	Message   string `json:"message"`
}

func (a apiPost) toPost(channelType string) Post {
	return Post{
		ID:          a.ID,
		ChannelID:   a.ChannelID,
		RootID:      a.RootID,
		UserID:      a.UserID,
		Message:     a.Message,
		ChannelType: channelType,
	}
}

// ---- WebSocket event stream ----

// wsEvent is the envelope Mattermost pushes over the WebSocket.
type wsEvent struct {
	Event string `json:"event"`
	Data  struct {
		Post        string `json:"post"`         // JSON-encoded apiPost
		ChannelType string `json:"channel_type"` // "D", "O", "P"
	} `json:"data"`
}

func (c *client) Events(ctx context.Context) <-chan Post {
	out := make(chan Post)
	go func() {
		defer close(out)
		backoff := time.Second
		for ctx.Err() == nil {
			if err := c.stream(ctx, out); err != nil && ctx.Err() == nil {
				// Reconnect with capped exponential backoff.
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
				if backoff < 30*time.Second {
					backoff *= 2
				}
				continue
			}
			backoff = time.Second
		}
	}()
	return out
}

// stream connects, authenticates, and pumps "posted" events into out until the
// connection drops or ctx is cancelled.
func (c *client) stream(ctx context.Context, out chan<- Post) error {
	wsURL := wsScheme(c.baseURL) + "/api/v4/websocket"
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("dial websocket: %w", err)
	}
	defer conn.Close()

	// Authenticate over the socket using a challenge frame.
	auth := map[string]any{
		"seq":    1,
		"action": "authentication_challenge",
		"data":   map[string]string{"token": c.token},
	}
	if err := conn.WriteJSON(auth); err != nil {
		return fmt.Errorf("write auth challenge: %w", err)
	}

	// Close the connection when ctx is cancelled to unblock ReadJSON.
	go func() {
		<-ctx.Done()
		conn.Close()
	}()

	for {
		var ev wsEvent
		if err := conn.ReadJSON(&ev); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("read websocket: %w", err)
		}
		if ev.Event != "posted" || ev.Data.Post == "" {
			continue
		}
		var ap apiPost
		if err := json.Unmarshal([]byte(ev.Data.Post), &ap); err != nil {
			continue
		}
		select {
		case out <- ap.toPost(ev.Data.ChannelType):
		case <-ctx.Done():
			return nil
		}
	}
}

func wsScheme(httpURL string) string {
	switch {
	case strings.HasPrefix(httpURL, "https://"):
		return "wss://" + strings.TrimPrefix(httpURL, "https://")
	case strings.HasPrefix(httpURL, "http://"):
		return "ws://" + strings.TrimPrefix(httpURL, "http://")
	default:
		return httpURL
	}
}
