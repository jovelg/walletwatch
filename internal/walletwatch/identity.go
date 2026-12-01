package walletwatch

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var addressPattern = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
var handlePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

type Identity struct {
	Label          string
	Entered        string
	EnteredAddress string
	Wallet         string
	Verified       bool
	Warning        string
}

type profile struct {
	ProxyWallet           string `json:"proxyWallet"`
	Name                  string `json:"name"`
	Pseudonym             string `json:"pseudonym"`
	DisplayUsernamePublic bool   `json:"displayUsernamePublic"`
}

// ParseInput accepts a literal label, raw address, or recognized official URL.
// It never fetches user-provided URLs.
func ParseInput(input string) (label, target string, err error) {
	target = strings.TrimSpace(input)
	if !strings.HasPrefix(target, "https://") && !strings.HasPrefix(target, "http://") {
		if index := strings.IndexByte(target, '='); index >= 0 {
			label, target = strings.TrimSpace(target[:index]), strings.TrimSpace(target[index+1:])
			if label == "" {
				return "", "", errors.New("wallet label cannot be empty")
			}
		}
	}
	if strings.Contains(target, "://") {
		u, parseErr := url.Parse(target)
		if parseErr != nil || u.Scheme != "https" || (u.Host != "polymarket.com" && u.Host != "www.polymarket.com") || u.User != nil {
			return "", "", errors.New("only official https://polymarket.com profile URLs are supported")
		}
		path := strings.Trim(u.Path, "/")
		path = strings.TrimPrefix(path, "profile/")
		if strings.Contains(path, "/") {
			return "", "", errors.New("unsupported profile URL path; supply a wallet address")
		}
		target = path
	}
	if addressPattern.MatchString(target) {
		return label, strings.ToLower(target), nil
	}
	if strings.HasPrefix(target, "@") && handlePattern.MatchString(strings.TrimPrefix(target, "@")) {
		return label, target, nil
	}
	return "", "", errors.New("supply a 0x wallet address or exact @handle (optionally label=target)")
}

func (c *Client) publicProfile(ctx context.Context, address string) (*profile, error) {
	var p *profile
	if err := c.get(ctx, c.ProfileURL, "/public-profile", url.Values{"address": {address}}, &p); err != nil {
		return nil, err
	}
	if p == nil || !addressPattern.MatchString(p.ProxyWallet) {
		return nil, errors.New("public profile has no valid proxyWallet")
	}
	p.ProxyWallet = strings.ToLower(p.ProxyWallet)
	return p, nil
}

// A hidden display name is not a public handle. A public pseudonym can still
// match exactly; neither field is treated as a globally unique registry.
func exactProfileName(p profile, handle string) bool {
	return p.Pseudonym == handle || (p.DisplayUsernamePublic && p.Name == handle)
}

func (c *Client) exactHandle(ctx context.Context, handle string) (string, error) {
	matches := make(map[string]bool)
	// Search is fuzzy and not a unique-handle registry. Exhaust all advertised
	// pages before accepting an exact name/pseudonym and revalidate the mapping.
	for pageNumber := 1; ; pageNumber++ {
		if pageNumber > 100 {
			return "", errors.New("profile search too broad to establish identity; supply a wallet address")
		}
		var result struct {
			Profiles   []profile `json:"profiles"`
			Pagination *struct {
				HasMore *bool `json:"hasMore"`
			} `json:"pagination"`
		}
		query := url.Values{"q": {handle}, "search_profiles": {"true"}, "search_tags": {"false"}, "limit_per_type": {"50"}, "page": {strconv.Itoa(pageNumber)}}
		if err := c.get(ctx, c.ProfileURL, "/public-search", query, &result); err != nil {
			return "", err
		}
		if result.Pagination == nil || result.Pagination.HasMore == nil {
			return "", errors.New("profile search missing pagination; supply a wallet address")
		}
		for _, p := range result.Profiles {
			if !exactProfileName(p, handle) {
				continue
			}
			if !addressPattern.MatchString(p.ProxyWallet) {
				return "", errors.New("exact profile lacks valid wallet; supply a wallet address")
			}
			matches[strings.ToLower(p.ProxyWallet)] = true
		}
		if !*result.Pagination.HasMore {
			break
		}
	}
	if len(matches) != 1 {
		return "", fmt.Errorf("@%s has %d exact wallet matches; supply a wallet address", handle, len(matches))
	}
	for wallet := range matches {
		p, err := c.publicProfile(ctx, wallet)
		if err != nil {
			return "", fmt.Errorf("revalidate @%s: %w", handle, err)
		}
		if p.ProxyWallet != wallet || !exactProfileName(*p, handle) {
			return "", errors.New("profile mapping changed or exact name not confirmed; supply a wallet address")
		}
		return wallet, nil
	}
	return "", errors.New("no exact profile; supply a wallet address")
}

func (c *Client) Resolve(ctx context.Context, input string) (Identity, error) {
	label, target, err := ParseInput(input)
	if err != nil {
		return Identity{}, err
	}
	identity := Identity{Label: label, Entered: input}
	if strings.HasPrefix(target, "@") {
		wallet, err := c.exactHandle(ctx, strings.TrimPrefix(target, "@"))
		if err != nil {
			return Identity{}, err
		}
		identity.Wallet, identity.Verified = wallet, true
	} else {
		identity.EnteredAddress, identity.Wallet = target, target
		p, err := c.publicProfile(ctx, target)
		if err != nil {
			identity.Warning = fmt.Sprintf("UNVERIFIED account address; profile resolution failed: %v", err)
		} else {
			identity.Wallet, identity.Verified = p.ProxyWallet, true
		}
	}
	if identity.Label == "" {
		if strings.HasPrefix(target, "@") {
			identity.Label = target
		} else {
			identity.Label = target[:8] + "…" + target[len(target)-4:]
		}
	}
	return identity, nil
}

// ResolveAll rejects duplicate trading wallets, including signer/proxy aliases.
func (c *Client) ResolveAll(ctx context.Context, inputs []string) ([]Identity, error) {
	identities := make([]Identity, 0, len(inputs))
	seen := make(map[string]bool)
	for _, input := range inputs {
		identity, err := c.Resolve(ctx, input)
		if err != nil {
			return nil, fmt.Errorf("wallet %q: %w", input, err)
		}
		if seen[identity.Wallet] {
			return nil, fmt.Errorf("duplicate resolved wallet %s", identity.Wallet)
		}
		seen[identity.Wallet] = true
		identities = append(identities, identity)
	}
	return identities, nil
}
