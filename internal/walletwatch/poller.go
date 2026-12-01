package walletwatch

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

const (
	History = "HISTORY"
	New     = "NEW"
	CatchUp = "CATCH-UP"
	MaxRows = 200
)

type Config struct {
	Interval time.Duration
	Lookback time.Duration
	Overlap  time.Duration
}

func DefaultConfig() Config {
	return Config{Interval: 2 * time.Second, Lookback: 15 * time.Minute, Overlap: 5 * time.Minute}
}

type Observation struct {
	Trade      Trade
	Identity   Identity
	Class      string
	Observed   time.Time
	Occurrence int
	key        fingerprint
}

// No API fill ID is available. Metadata is deliberately excluded because
// titles, outcomes and event links may be enriched between identical replays.
type fingerprint struct {
	Timestamp                                                int64
	Transaction, Wallet, Token, Condition, Side, Price, Size string
}

func tradeKey(t Trade) fingerprint {
	return fingerprint{t.Timestamp, strings.ToLower(t.TransactionHash), strings.ToLower(t.Wallet), t.TokenID, t.ConditionID, t.Side, t.Price.String(), t.Size.String()}
}

func lessObservation(a, b Observation) bool {
	if a.Trade.Timestamp != b.Trade.Timestamp {
		return a.Trade.Timestamp > b.Trade.Timestamp
	}
	// A fixed field order gives stable selection/order at the same source second.
	ak, bk := a.key, b.key
	for _, pair := range [][2]string{{ak.Wallet, bk.Wallet}, {ak.Transaction, bk.Transaction}, {ak.Token, bk.Token}, {ak.Condition, bk.Condition}, {ak.Side, bk.Side}, {ak.Price, bk.Price}, {ak.Size, bk.Size}} {
		if pair[0] != pair[1] {
			return pair[0] < pair[1]
		}
	}
	return a.Occurrence < b.Occurrence
}

func retainObservation(rows []Observation, row Observation) []Observation {
	index := sort.Search(len(rows), func(i int) bool { return !lessObservation(rows[i], row) })
	if index >= MaxRows {
		return rows
	}
	rows = append(rows, Observation{})
	copy(rows[index+1:], rows[index:])
	rows[index] = row
	if len(rows) > MaxRows {
		rows = rows[:MaxRows]
	}
	return rows
}

type PollResult struct {
	Rows         []Observation
	At           time.Time
	Start, End   int64
	Count        int
	LatestSource int64
	Err          error
}

// Poller belongs to one wallet and runs at most one cycle at a time. Incomplete
// windows never change its replay counts or completed source-time boundary.
type Poller struct {
	Client      *Client
	Identity    Identity
	Config      Config
	initialized bool
	lastEnd     int64
	failed      bool
	counts      map[fingerprint]int
}

func NewPoller(client *Client, identity Identity, config Config) *Poller {
	return &Poller{Client: client, Identity: identity, Config: config, counts: make(map[fingerprint]int)}
}

func (p *Poller) Poll(ctx context.Context, now time.Time) PollResult {
	end := now.Unix()
	start := now.Add(-p.Config.Lookback).Unix()
	if p.initialized {
		start = p.lastEnd - int64(p.Config.Overlap/time.Second)
	}
	if start > end {
		start = end
	}
	result := PollResult{At: now, Start: start, End: end}
	counts := make(map[fingerprint]int)
	result.Err = p.Client.WalkTrades(ctx, p.Identity.Wallet, start, end, func(t Trade) error {
		key := tradeKey(t)
		counts[key]++
		result.Count++
		result.LatestSource = max(result.LatestSource, t.Timestamp)
		if counts[key] <= p.counts[key] {
			return nil
		}
		class := New
		if !p.initialized {
			class = History
		} else if p.failed || t.Timestamp < p.lastEnd || now.Sub(time.Unix(t.Timestamp, 0)) > max(2*p.Config.Interval, 5*time.Second) {
			class = CatchUp
		}
		result.Rows = retainObservation(result.Rows, Observation{Trade: t, Identity: p.Identity, Class: class, Observed: now, Occurrence: counts[key], key: key})
		return nil
	})
	if result.Err != nil {
		p.failed = true
		result.Rows, result.Count, result.LatestSource = nil, 0, 0
		return result
	}
	// Keep multiplicity maxima, including temporarily absent indexed rows. Only
	// prune behind the next replay boundary, never because a page omitted a row.
	boundary := end - int64(p.Config.Overlap/time.Second)
	for key := range p.counts {
		if key.Timestamp < boundary {
			delete(p.counts, key)
		}
	}
	for key, count := range counts {
		if key.Timestamp >= boundary && count > p.counts[key] {
			p.counts[key] = count
		}
	}
	p.initialized, p.failed, p.lastEnd = true, false, end
	return result
}

// numericValue is used only for presentation, never fill identity.
func numericValue(n json.Number) float64 { value, _ := n.Float64(); return value }
