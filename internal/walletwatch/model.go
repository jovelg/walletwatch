package walletwatch

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type walletState struct {
	identity    Identity
	poller      *Poller
	lastSuccess time.Time
	lastData    int64
	lastCount   int
	err         error
	failures    int
	next        time.Time
	syncing     bool
}

type pollMessage struct {
	index  int
	result PollResult
}
type readyMessage int
type clockMessage time.Time

type Model struct {
	ctx             context.Context
	cancel          context.CancelFunc
	config          Config
	wallets         []walletState
	rows            []Observation
	entries         []displayEntry
	grouped         bool
	follow          bool
	anchor          observationID
	selectionNotice string
	selected        int
	details         bool
	detailOffset    int
	width, height   int
	now             time.Time
	quitting        bool
}

// NewModel starts one independent command chain per wallet. Requests and retry
// timers share a cancellation context; no wallet waits for a sibling's request.
func NewModel(ctx context.Context, client *Client, identities []Identity, config Config) Model {
	ctx, cancel := context.WithCancel(ctx)
	m := Model{ctx: ctx, cancel: cancel, config: config, width: 80, height: 24, now: time.Now(), follow: true}
	for _, identity := range identities {
		m.wallets = append(m.wallets, walletState{identity: identity, poller: NewPoller(client, identity, config), syncing: true})
	}
	return m
}

func (m Model) Init() tea.Cmd {
	commands := []tea.Cmd{clockCmd()}
	for i := range m.wallets {
		commands = append(commands, m.pollCmd(i))
	}
	return tea.Batch(commands...)
}

func (m Model) pollCmd(index int) tea.Cmd {
	poller, ctx := m.wallets[index].poller, m.ctx
	return func() tea.Msg { return pollMessage{index, poller.Poll(ctx, time.Now())} }
}

func (m Model) waitCmd(index int, delay time.Duration) tea.Cmd {
	ctx := m.ctx
	return func() tea.Msg {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
			return readyMessage(index)
		}
	}
}

func clockCmd() tea.Cmd {
	return tea.Tick(time.Second, func(now time.Time) tea.Msg { return clockMessage(now) })
}

func (m Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.KeyMsg:
		switch message.String() {
		case "q", "ctrl+c":
			m.quitting = true
			m.cancel()
			return m, tea.Quit
		case "esc":
			if m.details {
				m.details = false
				m.detailOffset = 0
			} else {
				m.quitting = true
				m.cancel()
				return m, tea.Quit
			}
		case "enter", "d":
			m.details = !m.details
			m.detailOffset = 0
			if m.details {
				m.follow = false
			}
		case "g", "G":
			if !m.details {
				previous := m.entries
				m.grouped = !m.grouped
				m.rebuildProjection(previous, true)
			}
		case "down", "j":
			if m.details {
				m.scrollDetails(1)
			} else {
				m.moveSelection(m.selected + 1)
			}
		case "up", "k":
			if m.details {
				m.scrollDetails(-1)
			} else {
				m.moveSelection(m.selected - 1)
			}
		case "pgdown":
			if m.details {
				m.scrollDetails(max(1, m.height-5))
			} else {
				m.moveSelection(m.selected + max(1, m.height-8))
			}
		case "pgup":
			if m.details {
				m.scrollDetails(-max(1, m.height-5))
			} else {
				m.moveSelection(m.selected - max(1, m.height-8))
			}
		case "home":
			if m.details {
				m.detailOffset = 0
			} else {
				m.moveSelection(0)
				m.follow = false
			}
		case "end":
			if m.details {
				m.detailOffset = m.detailMaxOffset(len(m.detailLines()))
			} else {
				m.moveSelection(len(m.entries) - 1)
			}
		}
	case tea.WindowSizeMsg:
		m.width, m.height = max(1, message.Width), max(1, message.Height)
		if m.details {
			m.scrollDetails(0)
		}
	case clockMessage:
		m.now = time.Time(message)
		return m, clockCmd()
	case readyMessage:
		index := int(message)
		m.wallets[index].syncing = true
		return m, m.pollCmd(index)
	case pollMessage:
		m.now = time.Now()
		state := &m.wallets[message.index]
		state.syncing = false
		delay := m.config.Interval
		if message.result.Err != nil {
			state.err = message.result.Err
			state.failures++
			delay = max(delay, min(time.Minute, time.Second*time.Duration(1<<min(state.failures, 6))))
			var httpError *HTTPError
			if errors.As(state.err, &httpError) {
				delay = max(delay, httpError.RetryAfter)
			}
		} else {
			state.err, state.failures = nil, 0
			state.lastSuccess, state.lastCount = m.now, message.result.Count
			previous := m.entries
			rowsChanged := false
			for _, row := range message.result.Rows {
				if len(m.rows) == MaxRows && lessObservation(m.rows[len(m.rows)-1], row) {
					continue
				}
				rowsChanged = true
				row.Observed = m.now
				m.rows = retainObservation(m.rows, row)
			}
			// Last source age describes all successful rows, including replay-only
			// cycles, not the wall clock of the newest HTTP response.
			state.lastData = max(state.lastData, message.result.LatestSource)
			if rowsChanged {
				m.rebuildProjection(previous, false)
				if m.details {
					m.scrollDetails(0)
				}
			}
		}
		state.next = m.now.Add(delay)
		return m, m.waitCmd(message.index, delay)
	}
	return m, nil
}

// safeText removes control and format characters, including ANSI/OSC introducers,
// bidi overrides and embedded newlines. User labels remain literal, never markup.
func safeText(value string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, value)
}

func clipped(value string, width int) string {
	return ansi.Truncate(safeText(value), max(1, width), "…")
}

func age(now time.Time, then time.Time) string {
	if then.IsZero() {
		return "never"
	}
	d := max(time.Duration(0), now.Sub(then))
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d/time.Minute), int(d/time.Second)%60)
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d/time.Minute)%60)
	}
	return fmt.Sprintf("%dd%dh", int(d/(24*time.Hour)), int(d/time.Hour)%24)
}

func marketLink(t Trade) string {
	if t.EventSlug != "" {
		return "https://polymarket.com/event/" + url.PathEscape(t.EventSlug)
	}
	if t.Slug != "" {
		return "https://polymarket.com/market/" + url.PathEscape(t.Slug)
	}
	return "No public market link supplied"
}

func observationDetails(row Observation, now time.Time) []string {
	t := row.Trade
	return []string{
		"Title: " + t.Title, "Outcome: " + t.Outcome,
		fmt.Sprintf("%s %s · %s shares · native price %s · %.4f¢ · $%.4f", row.Class, t.Side, t.Size, t.Price, numericValue(t.Price)*100, numericValue(t.Size)*numericValue(t.Price)),
		"Block time: " + time.Unix(t.Timestamp, 0).UTC().Format(time.RFC3339) + " (age " + age(now, time.Unix(t.Timestamp, 0)) + ")",
		"Observed: " + row.Observed.UTC().Format(time.RFC3339Nano),
		"Wallet label: " + row.Identity.Label, "Entered: " + row.Identity.Entered,
		"Entered address: " + row.Identity.EnteredAddress, "Trading wallet: " + row.Identity.Wallet,
		"Token: " + t.TokenID, "Condition: " + t.ConditionID, "Transaction: " + t.TransactionHash,
		marketLink(t),
		fmt.Sprintf("Occurrence %d; identity is inferred from public fields, not a unique fill ID.", row.Occurrence),
	}
}

func (m Model) detailLines() []string {
	lines := []string{"DETAILS — ↑/↓ scroll · Esc back"}
	if len(m.entries) > 0 {
		entry := m.entries[m.selected]
		if m.grouped {
			lines = append(lines,
				fmt.Sprintf("Grouped retained fills (last %d), not positions", MaxRows),
				fmt.Sprintf("Fills: %d · Shares: %s · VWAP: %s¢ · USD: $%s", entry.count(), decimal(entry.shares, 2), decimal(entry.price*100, 1), decimal(entry.usd, 2)),
				"Earliest source: "+time.Unix(entry.earliest, 0).UTC().Format(time.RFC3339),
				"Latest source: "+time.Unix(entry.latest, 0).UTC().Format(time.RFC3339),
				"Retained observations only; no net holdings, cost basis, P&L or unique group transaction is inferred.")
			for member := len(entry.members) - 1; member >= 0; member-- {
				lines = append(lines, "", fmt.Sprintf("Fill %d/%d", len(entry.members)-member, len(entry.members)))
				lines = append(lines, observationDetails(m.rows[entry.members[member]], m.now)...)
			}
		} else {
			lines = append(lines, observationDetails(m.rows[entry.rawIndex], m.now)...)
		}
	}
	for _, state := range m.wallets {
		lines = append(lines, "", state.identity.Label+": "+state.identity.Wallet)
		if state.identity.Warning != "" {
			lines = append(lines, state.identity.Warning)
		}
		if state.err != nil {
			lines = append(lines, "ERROR: "+state.err.Error())
		}
	}
	lines = append(lines, "", "PUBLIC API polling, maker+taker. Source timestamps are indexed block times, not exchange execution latency. Coverage is not guaranteed complete or instant; API minimum size is 0.01 shares. Replay uses occurrence counts in a bounded overlap window; older late-indexed trades can be missed, and identical fields cannot establish unique fill identity.")
	var wrapped []string
	for _, line := range lines {
		wrapped = append(wrapped, strings.Split(ansi.Hardwrap(safeText(line), m.width, true), "\n")...)
	}
	return wrapped
}

func (m Model) detailMaxOffset(lineCount int) int {
	return max(0, lineCount-max(1, m.height-1))
}

func (m *Model) scrollDetails(delta int) {
	maxOffset := m.detailMaxOffset(len(m.detailLines()))
	// Normalize before moving so a shorter detail document cannot absorb Up.
	m.detailOffset = min(maxOffset, max(0, min(m.detailOffset, maxOffset)+delta))
}

func (m Model) View() string {
	if m.quitting {
		return ""
	}
	var lines []string
	if m.details {
		all := m.detailLines()
		capacity := max(1, m.height-1)
		start := min(m.detailOffset, m.detailMaxOffset(len(all)))
		lines = append(lines, all[start:min(len(all), start+capacity)]...)
		footer := fmt.Sprintf("Details %d–%d/%d · ↑↓ PgUp/PgDn · Esc back · q quit", start+1, min(len(all), start+capacity), len(all))
		if m.selectionNotice != "" {
			footer = m.selectionNotice + " · " + footer
		}
		lines = append(lines, footer)
	} else {
		lines = append(lines, "READ-ONLY · Polymarket wallet blotter",
			fmt.Sprintf("PUBLIC API polling %s · maker+taker · indexed block time · not instant/complete", m.config.Interval))
		for _, state := range m.wallets {
			status := "syncing"
			if !state.lastSuccess.IsZero() {
				status = fmt.Sprintf("poll %s · window %d trades · data %s", age(m.now, state.lastSuccess), state.lastCount, age(m.now, time.Unix(state.lastData, 0)))
				if state.lastData == 0 {
					status = fmt.Sprintf("poll %s · window %d trades · data none", age(m.now, state.lastSuccess), state.lastCount)
				}
				if state.syncing {
					status += " · polling"
				}
			}
			if state.err != nil {
				status = fmt.Sprintf("ERROR %s · retry %s · OK %s", state.err, age(state.next, m.now), age(m.now, state.lastSuccess))
			}
			if !state.identity.Verified || state.identity.Warning != "" {
				status += " · UNVERIFIED (d)"
			}
			label := state.identity.Label
			if label == "" {
				label = state.identity.Wallet
			}
			lines = append(lines, clipped(label, 12)+" · "+safeText(status))
		}
		table := m.tableLayout()
		// Reserve the table and both footers even on a short terminal.
		if len(lines) > max(0, m.height-4) {
			lines = lines[:max(0, m.height-4)]
		}
		lines = append(lines, table.header())
		capacity := max(0, m.height-len(lines)-2)
		if len(m.entries) == 0 && capacity > 0 {
			lines = append(lines, "No retained observations yet.")
		} else if capacity > 0 {
			start := max(0, m.selected-capacity+1)
			for i := start; i < min(len(m.entries), start+capacity); i++ {
				lines = append(lines, m.tableRow(table, i))
			}
		}
		status := fmt.Sprintf("%d retained fills (max %d) · raw · g group", len(m.rows), MaxRows)
		if m.grouped {
			status = fmt.Sprintf("%d groups · grouped retained fills (last %d), not positions", len(m.entries), MaxRows)
		}
		if m.follow {
			status += " · LIVE EDGE"
		}
		if table.compact {
			status = "compact: Enter for full values · " + status
		}
		if m.selectionNotice != "" {
			status = m.selectionNotice + " · " + status
		}
		lines = append(lines, status, "↑↓ j/k · Home oldest · End latest · g/G group · Enter details · q quit")
	}
	if len(lines) > m.height {
		lines = lines[:m.height]
	}
	for i := range lines {
		lines[i] = ansi.Truncate(lines[i], m.width, "…")
	}
	if len(lines) > 0 {
		lines[0] = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("81")).Render(lines[0])
	}
	return strings.Join(lines, "\n")
}
