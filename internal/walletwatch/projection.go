package walletwatch

import (
	"sort"
	"strings"
)

type observationID struct {
	wallet     string
	key        fingerprint
	occurrence int
}

func observationIdentity(row Observation) observationID {
	return observationID{strings.ToLower(row.Identity.Wallet), row.key, row.Occurrence}
}

type fillGroupKey struct {
	wallet, condition, token, side string
	// Incomplete native identity must never merge unrelated observations.
	separate int
}

type displayEntry struct {
	key                fillGroupKey
	rawIndex           int
	members            []int
	shares, usd, price float64
	earliest, latest   int64
}

func (e displayEntry) count() int {
	if e.members == nil {
		return 1
	}
	return len(e.members)
}

func (e displayEntry) contains(rows []Observation, id observationID) bool {
	if e.members == nil {
		return observationIdentity(rows[e.rawIndex]) == id
	}
	for _, index := range e.members {
		if observationIdentity(rows[index]) == id {
			return true
		}
	}
	return false
}

// projectRows only runs when retained observations or the view mode change.
// Poller storage stays newest-first; the UI is chronological, including groups
// ordered by their latest retained source activity, not by an inferred position.
func projectRows(rows []Observation, grouped bool) []displayEntry {
	entries := make([]displayEntry, 0, len(rows))
	if !grouped {
		for i := len(rows) - 1; i >= 0; i-- {
			t := rows[i].Trade
			shares, price := numericValue(t.Size), numericValue(t.Price)
			entries = append(entries, displayEntry{rawIndex: i, shares: shares, price: price, usd: shares * price, earliest: t.Timestamp, latest: t.Timestamp})
		}
		return entries
	}
	groups := make(map[fillGroupKey]int, len(rows))
	for i, row := range rows {
		t := row.Trade
		key := fillGroupKey{wallet: strings.ToLower(row.Identity.Wallet), condition: strings.ToLower(t.ConditionID), token: t.TokenID, side: t.Side}
		if key.wallet == "" || key.condition == "" || key.token == "" || key.side == "" {
			key.separate = i + 1
		}
		index, exists := groups[key]
		if !exists {
			index = len(entries)
			groups[key] = index
			entries = append(entries, displayEntry{key: key, rawIndex: i, earliest: t.Timestamp, latest: t.Timestamp})
		}
		entry := &entries[index]
		entry.members = append(entry.members, i)
		entry.shares += numericValue(t.Size)
		entry.usd += numericValue(t.Size) * numericValue(t.Price)
		entry.earliest = min(entry.earliest, t.Timestamp)
		entry.latest = max(entry.latest, t.Timestamp)
	}
	for i := range entries {
		if entries[i].shares != 0 {
			entries[i].price = entries[i].usd / entries[i].shares
		}
	}
	// Stable tie order comes from the existing deterministic source ordering.
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].latest != entries[j].latest {
			return entries[i].latest < entries[j].latest
		}
		return entries[i].rawIndex > entries[j].rawIndex
	})
	return entries
}

func (m *Model) moveSelection(index int) {
	m.selected = max(0, min(index, len(m.entries)-1))
	m.follow = len(m.entries) == 0 || m.selected == len(m.entries)-1
	m.selectionNotice = ""
	if len(m.entries) > 0 {
		m.anchor = observationIdentity(m.rows[m.entries[m.selected].rawIndex])
	}
}

func (m *Model) rebuildProjection(previous []displayEntry, toggled bool) {
	oldIndex := m.selected
	var oldKey fillGroupKey
	if oldIndex < len(previous) {
		oldKey = previous[oldIndex].key
	}
	m.entries = projectRows(m.rows, m.grouped)
	if len(m.entries) == 0 {
		m.selected = 0
		return
	}
	if m.follow && !m.details {
		m.moveSelection(len(m.entries) - 1)
		return
	}
	for i, entry := range m.entries {
		// Complete group keys survive new members, reordering and member eviction.
		if (!toggled && m.grouped && oldKey.separate == 0 && entry.key == oldKey) || entry.contains(m.rows, m.anchor) {
			m.selected = i
			if !entry.contains(m.rows, m.anchor) {
				m.anchor = observationIdentity(m.rows[entry.rawIndex])
			}
			return
		}
	}
	m.selected = min(oldIndex, len(m.entries)-1)
	m.anchor = observationIdentity(m.rows[m.entries[m.selected].rawIndex])
	if len(previous) > 0 {
		m.selectionNotice = "Selected fill left retained window; selection moved"
		if m.details {
			m.detailOffset = 0
		}
	}
}
