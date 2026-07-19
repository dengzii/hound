package application

import (
	"container/list"
	"crypto/sha256"
	"encoding/binary"
	"strconv"
	"sync"
	"time"

	"github.com/dengzii/hound/internal/domain"
)

type EmbeddingCacheOptions struct {
	Enabled    bool
	MaxEntries int
	TTL        time.Duration
}

type embeddingCacheEntry struct {
	key       [sha256.Size]byte
	vector    []float32
	expiresAt time.Time
}

type embeddingCache struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	entries    map[[sha256.Size]byte]*list.Element
	recent     *list.List
}

func newEmbeddingCache(options EmbeddingCacheOptions) *embeddingCache {
	if !options.Enabled || options.MaxEntries <= 0 || options.TTL <= 0 {
		return nil
	}
	return &embeddingCache{
		maxEntries: options.MaxEntries,
		ttl:        options.TTL,
		entries:    make(map[[sha256.Size]byte]*list.Element, options.MaxEntries),
		recent:     list.New(),
	}
}

func embeddingCacheKey(model string, dimensions int, purpose domain.EmbeddingPurpose, instruction, input string) [sha256.Size]byte {
	hash := sha256.New()
	for _, value := range []string{"embedding-cache-v1", model, strconv.Itoa(dimensions), string(purpose), instruction, input} {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = hash.Write(size[:])
		_, _ = hash.Write([]byte(value))
	}
	var result [sha256.Size]byte
	copy(result[:], hash.Sum(nil))
	return result
}

func (cache *embeddingCache) Get(key [sha256.Size]byte, now time.Time) ([]float32, bool) {
	if cache == nil {
		return nil, false
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	element := cache.entries[key]
	if element == nil {
		return nil, false
	}
	entry := element.Value.(*embeddingCacheEntry)
	if !now.Before(entry.expiresAt) {
		cache.remove(element)
		return nil, false
	}
	cache.recent.MoveToFront(element)
	return append([]float32(nil), entry.vector...), true
}

func (cache *embeddingCache) Put(key [sha256.Size]byte, vector []float32, now time.Time) {
	if cache == nil || len(vector) == 0 {
		return
	}
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if element := cache.entries[key]; element != nil {
		entry := element.Value.(*embeddingCacheEntry)
		entry.vector = append(entry.vector[:0], vector...)
		entry.expiresAt = now.Add(cache.ttl)
		cache.recent.MoveToFront(element)
		return
	}
	entry := &embeddingCacheEntry{key: key, vector: append([]float32(nil), vector...), expiresAt: now.Add(cache.ttl)}
	cache.entries[key] = cache.recent.PushFront(entry)
	for len(cache.entries) > cache.maxEntries {
		cache.remove(cache.recent.Back())
	}
}

func (cache *embeddingCache) remove(element *list.Element) {
	if element == nil {
		return
	}
	entry := element.Value.(*embeddingCacheEntry)
	delete(cache.entries, entry.key)
	cache.recent.Remove(element)
}
