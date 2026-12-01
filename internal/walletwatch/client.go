// Package walletwatch observes public indexed trades. It has no order or credential APIs.
package walletwatch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultDataURL    = "https://data-api.polymarket.com"
	DefaultProfileURL = "https://gamma-api.polymarket.com"
)

// Client endpoints may be replaced with local HTTP servers in deterministic tests.
// The command always uses the HTTPS production defaults.
type Client struct {
	HTTP       *http.Client
	DataURL    string
	ProfileURL string
}

func NewClient() *Client {
	return &Client{HTTP: &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" {
				return errors.New("public API redirect must use HTTPS")
			}
			if len(via) >= 10 {
				return errors.New("too many public API redirects")
			}
			return nil
		},
	}, DataURL: DefaultDataURL, ProfileURL: DefaultProfileURL}
}

// Trade uses the public v2 snake_case schema. Numbers retain their native decimal
// representation: display rounding must never collapse distinct fills.
type Trade struct {
	Wallet          string      `json:"proxy_wallet"`
	Side            string      `json:"side"`
	TokenID         string      `json:"token_id"`
	ConditionID     string      `json:"condition_id"`
	Size            json.Number `json:"size"`
	Price           json.Number `json:"price"`
	Timestamp       int64       `json:"timestamp"`
	Title           string      `json:"title"`
	Slug            string      `json:"slug"`
	EventSlug       string      `json:"event_slug"`
	Outcome         string      `json:"outcome"`
	OutcomeIndex    int         `json:"outcome_index"`
	TransactionHash string      `json:"transaction_hash"`
}

type HTTPError struct {
	Status     int
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("public API HTTP %d (%s)", e.Status, http.StatusText(e.Status))
}

func (c *Client) get(ctx context.Context, base, path string, query url.Values, dst any) error {
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	u.Path = strings.TrimRight(u.Path, "/") + path
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "clob-walletwatch/0.1")
	req.Header.Set("Accept", "application/json")
	response, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("public API request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		retry := time.Duration(0)
		if response.StatusCode == 429 || response.StatusCode == 503 {
			value := response.Header.Get("Retry-After")
			if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds > 0 {
				retry = time.Duration(seconds) * time.Second
			} else if when, err := http.ParseTime(value); err == nil {
				retry = max(time.Duration(0), time.Until(when))
			}
		}
		return &HTTPError{Status: response.StatusCode, RetryAfter: retry}
	}
	// A page is bounded, but a complete poll may consume arbitrarily many pages.
	reader := &io.LimitedReader{R: response.Body, N: 16 << 20}
	decoder := json.NewDecoder(reader)
	decoder.UseNumber()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("decode public API: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("invalid or oversized public API response")
	}
	if reader.N == 0 {
		return errors.New("public API page exceeds 16 MiB")
	}
	return nil
}

// WalkTrades visits every page for one fixed inclusive source-time window. A
// caller must stage changes until this returns nil: later pages can fail.
func (c *Client) WalkTrades(ctx context.Context, wallet string, start, end int64, visit func(Trade) error) error {
	query := url.Values{"user": {wallet}, "taker_only": {"false"}, "limit": {"500"}, "start": {strconv.FormatInt(start, 10)}, "end": {strconv.FormatInt(end, 10)}}
	seenCursors := make(map[string]bool)
	for {
		var page struct {
			Data       []Trade `json:"data"`
			Pagination *struct {
				HasMore    *bool   `json:"has_more"`
				NextCursor *string `json:"next_cursor"`
			} `json:"pagination"`
		}
		if err := c.get(ctx, c.DataURL, "/v2/trades", query, &page); err != nil {
			return err
		}
		if page.Data == nil || page.Pagination == nil || page.Pagination.HasMore == nil {
			return errors.New("missing v2 data/pagination envelope")
		}
		for _, trade := range page.Data {
			if !strings.EqualFold(trade.Wallet, wallet) {
				continue
			}
			price, priceErr := trade.Price.Float64()
			size, sizeErr := trade.Size.Float64()
			if priceErr != nil || sizeErr != nil || price < 0 || price > 1 || size < 0 || (trade.Side != "BUY" && trade.Side != "SELL") || trade.TokenID == "" || trade.TransactionHash == "" || trade.Timestamp <= 0 {
				return errors.New("invalid public trade fields")
			}
			if trade.Timestamp < start || trade.Timestamp > end {
				return errors.New("public trade outside requested source-time window")
			}
			trade.Wallet = strings.ToLower(trade.Wallet)
			if err := visit(trade); err != nil {
				return err
			}
		}
		pagination := page.Pagination
		if !*pagination.HasMore {
			if pagination.NextCursor != nil && *pagination.NextCursor != "" {
				return errors.New("terminal page has unexpected next_cursor")
			}
			return nil
		}
		if pagination.NextCursor == nil || *pagination.NextCursor == "" || seenCursors[*pagination.NextCursor] {
			return errors.New("missing or repeating pagination cursor")
		}
		seenCursors[*pagination.NextCursor] = true
		query.Set("cursor", *pagination.NextCursor)
	}
}
