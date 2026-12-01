package supervisorstore

import (
	"errors"
	"fmt"

	"local-ai-runtime/internal/supervisorcontract"
)

var (
	ErrNotFound        = errors.New("supervisor store does not exist")
	ErrAlreadyExists   = errors.New("supervisor store already exists")
	ErrCorrupt         = errors.New("supervisor store is corrupt")
	ErrIncompatible    = errors.New("supervisor store is incompatible")
	ErrLocked          = errors.New("supervisor store is locked by another writer")
	ErrClosed          = errors.New("supervisor store is closed")
	ErrCommitUncertain = errors.New("supervisor store commit outcome is uncertain")
	ErrInvalidInput    = errors.New("supervisor store record input is invalid")
	ErrRecordConflict  = errors.New("supervisor store record conflicts with history")
	ErrRecordTooLarge  = errors.New("supervisor store record exceeds configured size limit")
	ErrIncompleteTail  = errors.New("supervisor store has an incomplete journal tail")
	ErrUnsupported     = errors.New("supervisor store operation is unsupported")
)

type Error struct {
	Kind error
	Code supervisorcontract.ErrorCode
	Op   string
	Err  error
}

func (e *Error) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("%s: %s", e.Op, e.Kind)
	}
	if e.Code != "" {
		return fmt.Sprintf("%s: %s (%s): %v", e.Op, e.Code, e.Kind, e.Err)
	}
	return fmt.Sprintf("%s: %s: %v", e.Op, e.Kind, e.Err)
}

func (e *Error) Unwrap() error { return e.Kind }

func storeError(op string, kind error, err error) error {
	return &Error{Kind: kind, Op: op, Err: err}
}

func contractError(op string, err error) error {
	if err == nil {
		return nil
	}
	var validation *supervisorcontract.ValidationError
	if errors.As(err, &validation) {
		return &Error{Kind: ErrInvalidInput, Code: validation.Code, Op: op, Err: err}
	}
	return &Error{Kind: ErrInvalidInput, Op: op, Err: err}
}

func contractFailure(op string, code supervisorcontract.ErrorCode, detail string) error {
	return &Error{Kind: ErrInvalidInput, Code: code, Op: op, Err: errors.New(detail)}
}
