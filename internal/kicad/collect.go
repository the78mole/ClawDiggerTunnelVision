package kicad

import (
	"iter"
	"slices"
)

const fewKeys = 8

// ordered is a map that keeps the order in which its keys came. There can be millions with a few keys, which need no real map.
type ordered[V any] struct {
	keys   []string
	values []V
	places map[string]int // only with more than a few keys
}

func (o *ordered[V]) place(key string) int {
	if o.places == nil {
		return slices.Index(o.keys, key)
	}
	if place, ok := o.places[key]; ok {
		return place
	}
	return -1
}

func (o *ordered[V]) len() int { return len(o.keys) }

func (o *ordered[V]) get(key string) (value V, ok bool) {
	if place := o.place(key); place >= 0 {
		return o.values[place], true
	}
	return value, false
}

// at gives the value to change it. Without one it begins with the zero value.
func (o *ordered[V]) at(key string) *V {
	place := o.place(key)
	if place < 0 {
		place = len(o.keys)
		var value V
		o.keys, o.values = append(o.keys, key), append(o.values, value)
		if o.places != nil {
			o.places[key] = place
		} else if len(o.keys) > fewKeys {
			o.places = map[string]int{}
			for i, one := range o.keys {
				o.places[one] = i
			}
		}
	}
	return &o.values[place]
}

// set keeps the place of a key that is already there.
func (o *ordered[V]) set(key string, value V) { *o.at(key) = value }

func (o *ordered[V]) all() iter.Seq2[string, V] {
	return func(yield func(string, V) bool) {
		for i, key := range o.keys {
			if !yield(key, o.values[i]) {
				return
			}
		}
	}
}

// only the entries that keep allows.
func (o *ordered[V]) only(keep func(key string, value V) bool) ordered[V] {
	var found ordered[V]
	for key, value := range o.all() {
		if keep(key, value) {
			found.set(key, value)
		}
	}
	return found
}

// union of the keys, first those of one.
func union[V any](one, other *ordered[V]) []string {
	keys := slices.Clone(one.keys)
	for _, key := range other.keys {
		if one.place(key) < 0 {
			keys = append(keys, key)
		}
	}
	return keys
}

// counter of elements. Those with the same key are the same.
type counter[V any] struct{ ordered[counted[V]] }

type counted[V any] struct {
	count int
	value V
}

func (c *counter[V]) add(key string, value V) { c.addMany(key, value, 1) }

func (c *counter[V]) addMany(key string, value V, count int) {
	one := c.at(key)
	one.count, one.value = one.count+count, value
}

// minus gives what is here more often than in the other one.
func (c *counter[V]) minus(other *counter[V]) *counter[V] {
	found := &counter[V]{}
	for key, one := range c.all() {
		there, _ := other.get(key)
		if more := one.count - there.count; more > 0 {
			found.addMany(key, one.value, more)
		}
	}
	return found
}

// equal: nothing is in one of them more often.
func (c *counter[V]) equal(other *counter[V]) bool {
	if c.len() != other.len() {
		return false
	}
	for key, one := range c.all() {
		if there, _ := other.get(key); there.count != one.count {
			return false
		}
	}
	return true
}
