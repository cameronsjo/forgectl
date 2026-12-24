package sessions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestNoAnswer(t *testing.T) {
	refused := &net.OpError{Op: "dial", Err: errors.New("connection refused")}
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"dial refused":          {refused, true},
		"name does not resolve": {&net.DNSError{Err: "no such host"}, true},
		"connect timeout":       {context.DeadlineExceeded, true},
		"server hung up":        {io.ErrUnexpectedEOF, true},
		"server starting":       {&pgconn.PgError{Code: "57P03"}, true},
		"too many connections":  {&pgconn.PgError{Code: "53300"}, true},
		"password rejected":     {&pgconn.PgError{Code: "28P01"}, false},
		"one host refused, the other rejected the password": {errors.Join(refused, &pgconn.PgError{Code: "28P01"}), false},
		"TLS alert": {&net.OpError{Op: "remote error", Err: errors.New("tls: bad certificate")}, false},
		"other":     {errors.New("server refused TLS connection"), false},
	} {
		if got := noAnswer(fmt.Errorf("connect: %w", tt.err)); got != tt.want {
			t.Errorf("%s: noAnswer = %v, want %v", name, got, tt.want)
		}
	}
}

// TestConnectConcordance_Unreachable drives the real driver: a refused port
// matches ErrUnreachable, and a DSN that does not parse or a canceled caller
// does not.
func TestConnectConcordance_Unreachable(t *testing.T) {
	const refused = "postgres://u@127.0.0.1:1/x?sslmode=disable"
	if _, err := ConnectConcordance(t.Context(), refused); !errors.Is(err, ErrUnreachable) {
		t.Errorf("refused: err = %v, want ErrUnreachable", err)
	}
	if _, err := ConnectConcordance(t.Context(), "postgres://u@127.0.0.1:notaport/x"); err == nil || errors.Is(err, ErrUnreachable) {
		t.Errorf("malformed DSN: err = %v, want an error that is not ErrUnreachable", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ConnectConcordance(ctx, refused); err == nil || errors.Is(err, ErrUnreachable) {
		t.Errorf("canceled: err = %v, want an error that is not ErrUnreachable", err)
	}
}
