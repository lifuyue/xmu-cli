package school

import (
	"encoding/json"
	"strings"
	"time"
)

// Cache is restricted to normalized course metadata and expanded schedules.
// Sensitive write preflights, grades, exams and assignment states are live.
type Cache struct {
	entries map[string]cached
	Hits    map[string]time.Time
	Changed bool
	fresh   bool
}
type cached struct {
	Saved time.Time `json:"saved"`
	Rows  Rows      `json:"rows"`
}

func ttl(key string) time.Duration {
	switch {
	case key == "courses" || key == "semesters":
		return 5 * time.Minute
	case strings.HasPrefix(key, "schedule/"):
		return 2 * time.Minute
	}
	return 0
}
func NewCache(b []byte, fresh bool, now time.Time) *Cache {
	c := &Cache{fresh: fresh, entries: map[string]cached{}, Hits: map[string]time.Time{}}
	var in map[string]cached
	if len(b) > 0 && json.Unmarshal(b, &in) == nil {
		for k, e := range in {
			if e.Rows == nil || e.Saved.After(now) || now.Sub(e.Saved) >= ttl(k) {
				c.Changed = true
				continue
			}
			c.entries[k] = e
		}
	}
	return c
}
func (c *Cache) read(k string) Rows {
	if c == nil || c.fresh {
		return nil
	}
	e, ok := c.entries[k]
	if !ok {
		return nil
	}
	c.Hits[k] = e.Saved
	return e.Rows
}
func (c *Cache) store(k string, rows Rows, t time.Time) {
	if c == nil || ttl(k) == 0 {
		return
	}
	// Keep one schedule per profile so arbitrary --week1 values cannot grow the file.
	if strings.HasPrefix(k, "schedule/") {
		for name := range c.entries {
			if strings.HasPrefix(name, "schedule/") {
				delete(c.entries, name)
			}
		}
	}
	c.entries[k] = cached{t, rows}
	c.Changed = true
}
func (c *Cache) Bytes() ([]byte, error) { return json.Marshal(c.entries) }
