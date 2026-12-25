package plex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// Recordings counts what Plex is recording from live TV right now. A server
// without a tuner has none.
func (c *Client) Recordings(ctx context.Context) (int, error) {
	resp, err := c.request(ctx, http.MethodGet, "/media/subscriptions/scheduled", nil)
	if errors.Is(err, ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	var out struct {
		MediaContainer struct {
			Ops []struct {
				Status string `json:"status"`
			} `json:"MediaGrabOperation"`
		} `json:"MediaContainer"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&out); err != nil {
		return 0, fmt.Errorf("plex recordings: decode: %w", err)
	}
	n := 0
	for _, op := range out.MediaContainer.Ops {
		if s := strings.ToLower(op.Status); s == "inprogress" || s == "recording" {
			n++
		}
	}
	return n, nil
}
