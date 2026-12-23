// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

//go:build !unix

package slot

import "context"

// Held is a slot this process holds.
type Held struct{}

// ID names the slot for Holds.
func (*Held) ID() string { return "" }

// Release gives the slot back.
func (*Held) Release() {}

// Acquire is unavailable without flock.
func (*Line) Acquire(context.Context, Request) (*Held, error) { return nil, ErrUnsupported }

// Holds is unavailable without flock.
func (*Line) Holds(context.Context, string) (bool, error) { return false, ErrUnsupported }

// Status is unavailable without flock.
func (*Line) Status(context.Context) (Status, error) { return Status{}, ErrUnsupported }
