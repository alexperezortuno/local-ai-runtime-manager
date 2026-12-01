package supervisor

import (
	"io"
	"sync"
)

type capture struct {
	mu        sync.Mutex
	data      []byte
	truncated bool
	complete  bool
	err       error
}

func (c *capture) read(r io.Reader, limit int) {
	buf := make([]byte, 32*1024)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			c.mu.Lock()
			if len(c.data) < limit {
				take := n
				if take > limit-len(c.data) {
					take = limit - len(c.data)
					c.truncated = true
				}
				c.data = append(c.data, buf[:take]...)
				if take < n {
					c.truncated = true
				}
			} else {
				c.truncated = true
			}
			c.mu.Unlock()
		}
		if err != nil {
			c.mu.Lock()
			c.complete = err == io.EOF
			if err != io.EOF {
				c.err = err
			}
			c.mu.Unlock()
			return
		}
	}
}

func (c *capture) snapshot() (state string, size int, truncated bool, err string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state = "partial"
	if c.complete {
		state = "complete"
	}
	if len(c.data) == 0 && c.complete {
		state = "empty"
	}
	if c.err != nil {
		state = "unavailable"
		err = c.err.Error()
	}
	return state, len(c.data), c.truncated, err
}
