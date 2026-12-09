package tasks

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
)

// Error mirrors the Rust command error shape: a stable code plus a message.
//
// cause is unexported on purpose: the wire shape is code+message, but a caller
// that has to tell two kinds of failure apart should not have to match text.
// An unexported field also keeps the JSON identical to the Rust contract —
// adding an exported one would change the command error every UI reads.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	cause   error
}

func (e Error) Error() string { return e.Message }

// Unwrap lets errors.Is see the sentinel a structured refusal stands for, so
// "the source is gone" can be one predicate no matter which call refused it.
func (e Error) Unwrap() error { return e.cause }

// failWithCode keeps the wire shape and attaches the sentinel the caller
// wants to be able to test for.
func failWithCode(code, message string, cause error) error {
	return Error{Code: code, Message: message, cause: cause}
}
func fail(code, message string) error { return Error{Code: code, Message: message} }

// Store reads the task document. A missing file means "no tasks yet", not an
// unreadable one; anything else that cannot be trusted is refused with the
// original file left untouched.
type Store struct{ Path string }

func (s Store) Load() (Data, error) {
	info, err := os.Lstat(s.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Data{}, fail("io_error", "任务文件不可读，原文件已保留")
	}
	if !info.Mode().IsRegular() || info.Size() > maxBytes {
		return Data{}, fail("read_only", "任务文件类型或容量不受支持，原文件已保留")
	}
	data, err := os.ReadFile(s.Path)
	if err != nil {
		return Data{}, fail("io_error", "任务文件不可读，原文件已保留")
	}
	var decoded Data
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return Data{}, fail("read_only", "任务文件损坏或版本不兼容，原文件已保留")
	}
	if err := decoded.Validate(); err != nil {
		return Data{}, fail("read_only", err.Error())
	}
	return decoded, nil
}
