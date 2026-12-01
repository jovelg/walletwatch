package walletwatch

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type tableColumn struct {
	name  string
	width int
	right bool
}

type tradeTable struct {
	columns []tableColumn
	compact bool
	width   int
}

func decimal(value float64, precision int) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "unavailable"
	}
	text := fmt.Sprintf("%.*f", precision, value)
	parts := strings.SplitN(text, ".", 2)
	integer := parts[0]
	start := 0
	if strings.HasPrefix(integer, "-") {
		start = 1
	}
	var result strings.Builder
	for i, r := range integer {
		if i > start && (len(integer)-i)%3 == 0 {
			result.WriteByte(',')
		}
		result.WriteRune(r)
	}
	if len(parts) == 2 {
		result.WriteByte('.')
		result.WriteString(parts[1])
	}
	return result.String()
}

func (m Model) entryCell(entry displayEntry, column string) string {
	row := m.rows[entry.rawIndex]
	switch column {
	case "AGE":
		return age(m.now, time.Unix(entry.latest, 0))
	case "WALLET":
		if row.Identity.Label != "" {
			return safeText(row.Identity.Label)
		}
		return safeText(row.Identity.Wallet)
	case "SIDE":
		return safeText(row.Trade.Side)
	case "OUTCOME":
		return safeText(row.Trade.Outcome)
	case "MARKET":
		return safeText(row.Trade.Title)
	case "FILLS":
		return fmt.Sprint(entry.count())
	case "SHARES":
		return decimal(entry.shares, 2)
	case "PRICE", "VWAP":
		return decimal(entry.price*100, 1) + "¢"
	case "USD":
		return "$" + decimal(entry.usd, 2)
	}
	return ""
}

func (m Model) tableLayout() tradeTable {
	names := []string{"AGE", "WALLET", "SIDE", "OUTCOME", "MARKET", "SHARES", "PRICE", "USD"}
	if m.grouped {
		names = []string{"WALLET", "SIDE", "OUTCOME", "MARKET", "FILLS", "SHARES", "VWAP", "USD"}
	}
	table := tradeTable{width: m.width}
	for _, name := range names {
		column := tableColumn{name: name, width: len(name), right: name == "FILLS" || name == "SHARES" || name == "PRICE" || name == "VWAP" || name == "USD"}
		switch name {
		case "WALLET":
			column.width = len(name)
		case "OUTCOME":
			column.width = len(name)
		case "MARKET":
			column.width = 8
		default:
			for _, entry := range m.entries {
				column.width = max(column.width, ansi.StringWidth(m.entryCell(entry, name)))
			}
		}
		table.columns = append(table.columns, column)
	}
	used := func() int {
		n := 2 + max(0, len(table.columns)-1)
		for _, column := range table.columns {
			n += column.width
		}
		return n
	}
	// Keep complete numeric values. Sacrifice secondary columns before USD;
	// this is explicit in the footer, never a clipped dollar amount.
	for _, hide := range []string{"AGE", "PRICE", "VWAP", "SHARES", "OUTCOME", "FILLS", "MARKET", "WALLET", "SIDE"} {
		if used() <= m.width {
			break
		}
		for i, column := range table.columns {
			if column.name == hide {
				table.columns = append(table.columns[:i], table.columns[i+1:]...)
				table.compact = true
				break
			}
		}
	}
	if used() > m.width {
		table.compact = true
		table.columns[0].width = max(0, m.width-2)
	}
	// Spend only the text's measured width (within readable caps) before giving
	// the remaining cells to MARKET; its eight-cell minimum is already reserved.
	for _, target := range []struct {
		name  string
		width int
	}{{"WALLET", 16}, {"OUTCOME", 18}, {"MARKET", m.width}} {
		desired := len(target.name)
		for _, entry := range m.entries {
			desired = max(desired, ansi.StringWidth(m.entryCell(entry, target.name)))
		}
		desired = min(desired, target.width)
		for i := range table.columns {
			if table.columns[i].name == target.name {
				table.columns[i].width += min(max(0, m.width-used()), max(0, desired-table.columns[i].width))
			}
		}
	}
	return table
}

func tableCell(value string, column tableColumn) string {
	if column.width <= 0 {
		return ""
	}
	if column.right && ansi.StringWidth(value) > column.width {
		// A terminal narrower than a single amount cannot show its digits safely.
		value = "Enter"
	}
	value = ansi.Truncate(value, column.width, "…")
	padding := strings.Repeat(" ", max(0, column.width-ansi.StringWidth(value)))
	if column.right {
		return padding + value
	}
	return value + padding
}

func (table tradeTable) header() string {
	cells := make([]string, 0, len(table.columns))
	for _, column := range table.columns {
		cells = append(cells, tableCell(column.name, column))
	}
	return ansi.Truncate("  "+strings.Join(cells, " "), table.width, "")
}

func (m Model) tableRow(table tradeTable, index int) string {
	entry := m.entries[index]
	cells := make([]string, 0, len(table.columns))
	for _, column := range table.columns {
		cell := tableCell(m.entryCell(entry, column.name), column)
		switch column.name {
		case "SIDE":
			color := lipgloss.Color("250")
			if m.rows[entry.rawIndex].Trade.Side == "BUY" {
				color = lipgloss.Color("42")
			}
			if m.rows[entry.rawIndex].Trade.Side == "SELL" {
				color = lipgloss.Color("203")
			}
			cell = lipgloss.NewStyle().Foreground(color).Render(cell)
		case "USD":
			style := lipgloss.NewStyle().Bold(true)
			if math.Abs(entry.usd) >= 10000 {
				style = style.Foreground(lipgloss.Color("229")).Underline(true)
			} else if math.Abs(entry.usd) >= 1000 {
				style = style.Foreground(lipgloss.Color("81"))
			}
			cell = style.Render(cell)
		}
		cells = append(cells, cell)
	}
	marker := "  "
	if index == m.selected {
		marker = "> "
	}
	return ansi.Truncate(marker+strings.Join(cells, " "), table.width, "")
}
