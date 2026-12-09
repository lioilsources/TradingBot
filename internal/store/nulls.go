package store

import "time"

// NilIfEpoch maps the 'epoch' sentinel used by aggregate queries to nil.
func NilIfEpoch(t time.Time) *time.Time {
	if t.Unix() == 0 {
		return nil
	}
	return &t
}
