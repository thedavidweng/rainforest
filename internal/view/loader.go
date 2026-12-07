package view

import "context"

type asyncEntry[T any] struct {
	state loadState
	value T
	err   string
}

type asyncMap[T any] map[string]*asyncEntry[T]

func (m asyncMap[T]) entry(key string) *asyncEntry[T] {
	st := m[key]
	if st == nil {
		st = &asyncEntry[T]{}
		m[key] = st
	}
	return st
}

func (m asyncMap[T]) stale() {
	for _, st := range m {
		if st.state != loadRunning {
			st.state = loadIdle
		}
	}
}

func asyncFor[T any](a *App, m asyncMap[T], key string, fetch func(context.Context) (T, error), done func(*asyncEntry[T], *T)) *asyncEntry[T] {
	st := m.entry(key)
	if st.state != loadIdle {
		return st
	}
	st.state = loadRunning
	a.do(func(ctx context.Context) func() {
		v, err := fetch(ctx)
		return func() {
			if err != nil {
				st.state, st.err = loadFailed, errMessage(err)
				return
			}
			prev := st.value
			st.state, st.value, st.err = loadDone, v, ""
			if done != nil {
				done(st, &prev)
			}
		}
	})
	return st
}
