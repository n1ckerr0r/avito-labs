package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/n1ckerr0r/avito-labs/internal/infra/resilience"
)

type Client struct {
	client *http.Client
	url    string
}

func New(url string, timeout time.Duration) *Client {
	return &Client{client: &http.Client{Timeout: timeout, Transport: otelhttp.NewTransport(http.DefaultTransport.(*http.Transport).Clone())}, url: strings.TrimRight(url, "/") + "/api/v1/push"}
}

func (c *Client) Request(ctx context.Context, trip, driver uuid.UUID) error {
	body, err := json.Marshal(map[string]any{"request_id": uuid.NewString(), "recipient_id": driver, "kind": "REQUEST_POSITION", "data": map[string]string{"trip_id": trip.String()}})
	if err != nil {
		return fmt.Errorf("encode push: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create push request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("push transport: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		err := fmt.Errorf("push HTTP status: %d", resp.StatusCode)
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			var delay time.Duration

			validAfter := false

			if resp.StatusCode == http.StatusTooManyRequests {
				value := resp.Header.Get("Retry-After")
				if seconds, e := strconv.Atoi(value); e == nil && seconds >= 0 {
					delay = time.Duration(seconds) * time.Second
					validAfter = true
				} else if at, e := http.ParseTime(value); e == nil {
					delay = max(0, time.Until(at))
					validAfter = true
				}
			}

			return &resilience.RetryError{Cause: err, After: delay, HasAfter: validAfter}
		}

		return err
	}

	return nil
}

func (c *Client) Close() {
	c.client.CloseIdleConnections()
}
