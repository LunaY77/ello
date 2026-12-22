// Package keylock provides a generic reference-counted keyed mutex map that
// serializes concurrent operations per key while automatically reclaiming map
// entries as soon as the last waiter unlocks, preventing unbounded map growth.
package keylock
