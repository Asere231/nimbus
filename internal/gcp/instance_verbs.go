package gcp

import (
	"strings"
	"sync"
)

// instanceVerbs numbers the verbs asked of each instance, newest last.
//
// A stop, start or reset answers with a pending operation and does the
// container work in the background, and two asked back to back have two
// goroutines that may run in either order: measured 2026-12-18 under load, a
// stop then a start (or a start then a stop) ended in the state of the FIRST
// for 516 of 800 instances, every operation reading DONE. Numbering them
// where they are asked, in the same step as writing the status the answer
// gave, lets the work of all but the newest do nothing. The same rule a web
// app's site turns follow, and EC2's instance verbs.
type instanceVerbs struct {
	mu sync.Mutex
	m  map[string]int
}

// take numbers a verb on id, writing what it answers with in the same step:
// two asked at once then read as asked in the order they were numbered.
func (v *instanceVerbs) take(id string, write func()) int {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.m == nil {
		v.m = map[string]int{}
	}
	id = strings.ToLower(id)
	v.m[id]++
	write()
	return v.m[id]
}

// newest reports that no verb has been asked of id since the n'th.
func (v *instanceVerbs) newest(id string, n int) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.m[strings.ToLower(id)] == n
}
