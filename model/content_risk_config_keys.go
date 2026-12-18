package model

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/riskcfg"
)

var ErrRiskConfigKey = errors.New("set CONTENT_RISK_CONFIG_KEYS to stable secrets of at least 32 bytes, newest first")
var ErrRiskKeyChanged = errors.New("re-enter node credentials after changing the endpoint or provider")

// Never fall back to the randomly generated per-process session secret.
func riskConfigSecrets() []string {
	for _, name := range []string{"CONTENT_RISK_CONFIG_KEYS", "CRYPTO_SECRET", "SESSION_SECRET"} {
		if value := os.Getenv(name); value != "" {
			if name == "CONTENT_RISK_CONFIG_KEYS" {
				return strings.Split(value, ",")
			}
			return []string{value}
		}
	}
	return nil
}

func riskConfigCipher(secret string) (cipher.AEAD, error) {
	if len(secret) < 32 {
		return nil, ErrRiskConfigKey
	}
	key := sha256.Sum256([]byte("lemonhub/content-risk/policy/v1\x00" + secret))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func sealRiskSettings(siteID int, cfg riskcfg.Config, draft bool) ([]byte, error) {
	// Even drafts must not persist credentials in URLs, which are returned
	// to the editor in clear text alongside masked key suffixes.
	for _, node := range cfg.Nodes {
		u, err := url.Parse(node.BaseURL)
		if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return nil, errors.Join(ErrRiskInvalid, errors.New("store credentials only in the node key list"))
		}
	}
	raw, err := common.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	for _, node := range cfg.Nodes {
		if len(node.Keys) == 0 {
			continue
		}
		secrets := riskConfigSecrets()
		if len(secrets) == 0 {
			return nil, ErrRiskConfigKey
		}
		aead, err := riskConfigCipher(secrets[0])
		if err != nil {
			return nil, err
		}
		aad := []byte(fmt.Sprintf("%d/%d/%t", siteID, cfg.Version, draft))
		return aead.Seal([]byte{1}, nil, raw, aad), nil
	}
	// A site may configure admission without any external credentials.
	return append([]byte{0}, raw...), nil
}

func openRiskSettings(siteID int, version int64, raw []byte, draft bool) (riskcfg.Config, error) {
	var cfg riskcfg.Config
	if len(raw) < 2 {
		return cfg, ErrRiskInvalid
	}
	data := raw[1:]
	switch raw[0] {
	case 0:
	case 1:
		aad := []byte(fmt.Sprintf("%d/%d/%t", siteID, version, draft))
		var plain []byte
		for _, secret := range riskConfigSecrets() {
			aead, err := riskConfigCipher(secret)
			if err != nil {
				continue
			}
			plain, err = aead.Open(nil, nil, data, aad)
			if err == nil {
				break
			}
		}
		if plain == nil {
			return cfg, ErrRiskConfigKey
		}
		data = plain
	default:
		return cfg, ErrRiskInvalid
	}
	if err := common.Unmarshal(data, &cfg); err != nil || cfg.Version != version {
		return riskcfg.Config{}, ErrRiskInvalid
	}
	if raw[0] == 0 {
		for _, node := range cfg.Nodes {
			if len(node.Keys) > 0 {
				return riskcfg.Config{}, ErrRiskConfigKey
			}
		}
	}
	return cfg, nil
}

func maskedRiskKey(key string) string {
	runes := []rune(key)
	if len(runes) <= 4 {
		return "****"
	}
	return "****" + string(runes[len(runes)-4:])
}

func ScrubRiskKeys(cfg riskcfg.Config) riskcfg.Config {
	cfg.Nodes = slices.Clone(cfg.Nodes)
	for i, node := range cfg.Nodes {
		cfg.Nodes[i].Keys = make([]string, len(node.Keys))
		for j, key := range node.Keys {
			cfg.Nodes[i].Keys[j] = maskedRiskKey(key)
		}
	}
	return cfg
}

func RestoreRiskKeys(ctx context.Context, siteID int, cfg *riskcfg.Config) error {
	if cfg == nil || siteID < 0 {
		return ErrRiskInvalid
	}
	var state RiskConfigState
	if err := DB.WithContext(ctx).Where("site_id = ?", siteID).Limit(1).Find(&state).Error; err != nil {
		return err
	}
	return state.restoreKeys(cfg)
}

// A masked key can only be sent back to the exact authorized destination.
// In particular, the policy tester cannot be used to relay a stored credential
// to a new host by changing the URL and retaining its displayed suffix.
func (state RiskConfigState) restoreKeys(cfg *riskcfg.Config) error {
	type destination struct{ id, url, provider, mask string }
	originals := make(map[destination]string)
	for _, draft := range []bool{true, false} {
		data := state.Published
		if draft {
			data = state.Draft
		}
		if len(data) == 0 {
			continue
		}
		old, err := openRiskSettings(state.SiteID, state.Version, data, draft)
		if err != nil {
			continue
		}
		for _, node := range old.Nodes {
			for _, stored := range node.Keys {
				dest := destination{node.ID, node.BaseURL, node.Provider, maskedRiskKey(stored)}
				if prior, ok := originals[dest]; ok && prior != stored {
					// Two different secrets with the same suffix are ambiguous.
					originals[dest] = ""
				} else {
					originals[dest] = stored
				}
			}
		}
	}
	// Never leave partially restored credentials in a failed request.
	nodes := slices.Clone(cfg.Nodes)
	for i, node := range cfg.Nodes {
		nodes[i].Keys = slices.Clone(node.Keys)
		for j, key := range node.Keys {
			if !strings.HasPrefix(key, "****") {
				continue
			}
			if cfg.Version != state.Version {
				return ErrRiskConflict
			}
			match := originals[destination{node.ID, node.BaseURL, node.Provider, key}]
			if match == "" {
				return ErrRiskKeyChanged
			}
			nodes[i].Keys[j] = match
		}
	}
	cfg.Nodes = nodes
	return nil
}
