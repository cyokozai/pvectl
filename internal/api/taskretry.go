package api

import "time"

// taskReadBackoff is the pause before each repeat of a task status read
// that failed in transit; its length is the number of repeats. Tests
// shorten it.
var taskReadBackoff = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second}
