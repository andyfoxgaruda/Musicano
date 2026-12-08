package musicano

import (
	"container/list"
	"sync"
)

const artworkMemoryLimit = 32 << 20

type artworkEntry struct {
	digest string
	image  []byte
}

type artworkCache struct {
	mu       sync.Mutex
	recent   list.List
	byDigest map[string]*list.Element
	bytes    int
}

func (c *artworkCache) get(digest string) []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.byDigest[digest]
	if !ok {
		return nil
	}
	c.recent.MoveToFront(element)
	return element.Value.(artworkEntry).image
}

func (c *artworkCache) put(digest string, img []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byDigest == nil {
		c.byDigest = make(map[string]*list.Element)
	}
	if _, exists := c.byDigest[digest]; exists {
		return
	}
	c.byDigest[digest] = c.recent.PushFront(artworkEntry{digest, img})
	c.bytes += len(img)
	for c.bytes > artworkMemoryLimit {
		last := c.recent.Back()
		item := last.Value.(artworkEntry)
		c.recent.Remove(last)
		delete(c.byDigest, item.digest)
		c.bytes -= len(item.image)
	}
}
