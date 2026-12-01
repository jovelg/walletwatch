// Command walletwatch displays explicitly selected public Polymarket wallets.
// It never loads credentials, places orders, or writes a trade log.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/jovelg/wallet-sniff/internal/walletwatch"
)

type walletFlags []string

func (w *walletFlags) String() string         { return fmt.Sprint([]string(*w)) }
func (w *walletFlags) Set(value string) error { *w = append(*w, value); return nil }

func run() int {
	defaults := walletwatch.DefaultConfig()
	var wallets walletFlags
	flag.Var(&wallets, "wallet", "wallet to watch; repeat: [label=]0xAddress, official profile URL, or exact @handle")
	interval := flag.Duration("interval", defaults.Interval, "poll interval per wallet, after each completed request")
	lookback := flag.Duration("lookback", defaults.Lookback, "initial HISTORY source-time lookback")
	overlap := flag.Duration("overlap", defaults.Overlap, "replay window before last completed poll; older delayed trades may be missed")
	timeout := flag.Duration("timeout", 12*time.Second, "HTTP request deadline (each page/profile request)")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: walletwatch -wallet 'label=0xAddress' [-wallet ...] [options]")
		fmt.Fprintln(flag.CommandLine.Output(), "Read-only PUBLIC API polling, not streaming. Maker+taker indexed block-time trades.")
		fmt.Fprintln(flag.CommandLine.Output(), "Not guaranteed complete/instant; API minimum size 0.01 shares. No credentials or orders.")
		fmt.Fprintln(flag.CommandLine.Output(), "Controls: arrows/j/k and PgUp/PgDn select (oldest top, newest bottom); Home oldest, End latest/follow.")
		fmt.Fprintln(flag.CommandLine.Output(), "g/G toggles retained-fill groups (last 200, not positions); default raw. Enter/d details; grouping disabled inside.")
		fmt.Fprintln(flag.CommandLine.Output(), "In details: arrows/pages scroll, Home/End top/bottom. Evicted selections reset details with a persistent notice.")
		fmt.Fprintln(flag.CommandLine.Output(), "Esc closes details or quits; q/Ctrl-C quit. Compact tables: Enter for complete values/provenance.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if len(wallets) == 0 || flag.NArg() != 0 {
		flag.Usage()
		fmt.Fprintln(os.Stderr, "walletwatch: supply at least one explicit -wallet; positional arguments are not supported")
		return 2
	}
	if *interval < time.Second || *lookback < time.Second || *overlap < time.Second || *timeout <= 0 {
		fmt.Fprintln(os.Stderr, "walletwatch: interval, lookback and overlap must be at least 1s; timeout must be positive")
		return 2
	}
	for _, input := range wallets {
		if _, _, err := walletwatch.ParseInput(input); err != nil {
			fmt.Fprintf(os.Stderr, "walletwatch: invalid wallet: %v\n", err)
			return 2
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	client := walletwatch.NewClient()
	client.HTTP.Timeout = *timeout
	identities, err := client.ResolveAll(ctx, wallets)
	if err != nil {
		fmt.Fprintf(os.Stderr, "walletwatch: identity resolution: %v\n", err)
		return 2
	}
	config := walletwatch.Config{Interval: *interval, Lookback: *lookback, Overlap: *overlap}
	model := walletwatch.NewModel(ctx, client, identities, config)
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithContext(ctx))
	if _, err := program.Run(); err != nil && ctx.Err() == nil {
		fmt.Fprintf(os.Stderr, "walletwatch: %v\n", err)
		return 1
	}
	return 0
}

func main() { os.Exit(run()) }
