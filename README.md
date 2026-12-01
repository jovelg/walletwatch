# walletwatch

`walletwatch` is a read-only terminal app for following trades by public Polymarket wallets. It polls Polymarket’s public APIs for maker and taker fills. No account, API key, or wallet connection is required. It never places orders or writes a trade log.

## Setup

Install [Go 1.25.6 or newer](https://go.dev/dl/) and Git, then build the CLI:

```sh
git clone https://github.com/jovelg/walletwatch.git
cd walletwatch
go build -o walletwatch ./cmd/walletwatch
./walletwatch -h
```

## Watch a wallet

Replace `@example` with the exact public handle you want to follow:

```sh
./walletwatch -wallet '@example'
```

You can also paste a `0x` wallet address (40 hex digits after `0x`) or an official profile URL such as `https://polymarket.com/@example`. If a handle is ambiguous or cannot be resolved, use the address instead.

Repeat `-wallet` to follow multiple wallets. In this example, `first` and `second` are local display labels; replace the example handles with the profiles you want to watch:

```sh
./walletwatch -wallet 'first=@example' -wallet 'second=@another-example' -lookback 30m -interval 5s
```

By default, the app looks back 15 minutes at startup and waits 2 seconds per wallet after each completed poll. It rechecks the previous 5 minutes for late-indexed trades. This is an indexed trade feed, not a live blockchain stream: fills can appear late or be missed.

## Read the feed

| Key | Action |
| --- | --- |
| `↑` / `↓` or `k` / `j` | Select a fill |
| `Enter` or `d` | Inspect the selected row; `Esc` returns to the table |
| `g` | Toggle between individual fills and a grouped view with volume-weighted average price (VWAP) |
| `End` | Jump to the newest row and resume following new fills |
| `q` or `Ctrl-C` | Quit |

The grouped view summarizes only the last 200 retained fills, not a wallet’s positions or lifetime activity.
