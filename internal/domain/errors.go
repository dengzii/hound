package domain

import "errors"

var (
	ErrNotImplemented  = errors.New("not implemented")
	ErrInvalidArgument = errors.New("invalid argument")
	ErrQueueFull       = errors.New("queue full")
	ErrUnavailable     = errors.New("capability unavailable")
	ErrUpstream        = errors.New("upstream service error")
)
