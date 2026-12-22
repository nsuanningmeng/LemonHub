package service

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/samber/hot"
)

type channelBinding struct {
	ChannelID int   `json:"channel_id"`
	ExpiresAt int64 `json:"expires_at_ms"`
}

// Redis already tracks TTL. Keep its integer values compatible with running nodes.
type channelBindingCodec struct{}

func (channelBindingCodec) Encode(binding channelBinding) (string, error) {
	return cachex.IntCodec{}.Encode(binding.ChannelID)
}

func (channelBindingCodec) Decode(raw string) (channelBinding, error) {
	id, err := cachex.IntCodec{}.Decode(raw)
	return channelBinding{ChannelID: id}, err
}

type channelAffinityStore struct {
	*cachex.HybridCache[channelBinding]
	local *hot.HotCache[string, channelBinding]
}

func newChannelAffinityStore() *channelAffinityStore {
	store := &channelAffinityStore{}
	cfg := cachex.HybridCacheConfig[channelBinding]{
		Namespace:  channelAffinityCacheNamespace,
		RedisCodec: channelBindingCodec{},
	}
	if common.RedisEnabled && common.RDB != nil {
		cfg.Redis = common.RDB
	} else {
		setting := operation_setting.GetChannelAffinitySetting()
		capacity := setting.MaxEntries
		if capacity <= 0 {
			capacity = 100_000
		}
		ttl := time.Duration(setting.DefaultTTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = time.Hour
		}
		store.local = hot.NewHotCache[string, channelBinding](hot.LRU, capacity).
			WithTTL(ttl).WithJanitor().Build()
		cfg.Memory = func() *hot.HotCache[string, channelBinding] { return store.local }
	}
	store.HybridCache = cachex.NewHybridCache(cfg)
	return store
}

func (s *channelAffinityStore) Get(key string) (int, bool, error) {
	binding, found, err := s.HybridCache.Get(key)
	return binding.ChannelID, found, err
}

func (s *channelAffinityStore) SetWithTTL(key string, id int, ttl time.Duration) error {
	binding := channelBinding{ChannelID: id, ExpiresAt: time.Now().Add(ttl).UnixMilli()}
	return s.HybridCache.SetWithTTL(key, binding, ttl)
}

const channelAffinitySnapshot = "channel-affinity-v1.json"

// RestoreChannelAffinityCache consumes the previous clean shutdown's snapshot
// before serving requests. A later crash must not resurrect cleared bindings.
func RestoreChannelAffinityCache(dir string) error {
	if dir == "" || getChannelAffinityCache().local == nil {
		return nil
	}
	path := filepath.Join(dir, channelAffinitySnapshot)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var bindings map[string]channelBinding
	if err := common.Unmarshal(data, &bindings); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	local := getChannelAffinityCache().local
	for key, binding := range bindings {
		remaining := time.Until(time.UnixMilli(binding.ExpiresAt))
		if remaining > 0 && binding.ChannelID > 0 {
			local.SetWithTTL(key, binding, remaining)
		}
	}
	return nil
}

// SaveChannelAffinityCache runs after HTTP handlers have finished recording
// successful requests. Only the current LRU contents are carried across restarts.
func SaveChannelAffinityCache(dir string) error {
	if dir == "" || getChannelAffinityCache().local == nil {
		return nil
	}
	path := filepath.Join(dir, channelAffinitySnapshot)
	bindings := getChannelAffinityCache().local.All()
	if len(bindings) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := common.Marshal(bindings)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".channel-affinity-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.Rename(f.Name(), path)
}
