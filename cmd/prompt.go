package cmd

import (
	"bufio"
	"context"
	"os"
	"strings"

	"golang.org/x/term"
)

// readPasswordCtx reads a secret from fd while watching ctx.Done(). If an
// interrupt cancels ctx while ReadPassword has terminal echo turned off, the
// original terminal state is restored before returning ctx.Err().
func readPasswordCtx(ctx context.Context, fd int) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	state, _ := term.GetState(fd)
	type res struct {
		b   []byte
		err error
	}
	ch := make(chan res, 1)
	go func() {
		b, err := term.ReadPassword(fd)
		ch <- res{b, err}
	}()
	select {
	case r := <-ch:
		return r.b, r.err
	case <-ctx.Done():
		if state != nil {
			_ = term.Restore(fd, state)
		}
		return nil, ctx.Err()
	}
}

// readLineCtx reads a newline-terminated confirmation line while watching ctx.
func readLineCtx(ctx context.Context, r *bufio.Reader) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	type res struct {
		s   string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := r.ReadString('\n')
		ch <- res{strings.TrimSpace(s), err}
	}()
	select {
	case out := <-ch:
		return out.s, out.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func stdinFD() int { return int(os.Stdin.Fd()) }
