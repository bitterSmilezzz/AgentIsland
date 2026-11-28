//go:build !darwin && !linux

package skillspackage

import (
	"errors"
	"os"
)

var errUnavailable = errors.New("本平台技能包管理尚未接入")

func openDirectory(string) (*os.File, error)             { return nil, errUnavailable }
func openChild(*os.File, string, bool) (*os.File, error) { return nil, errUnavailable }

func writeNew(*os.File, string, []byte, bool) error         { return errUnavailable }
func createDirExclusive(*os.File, string) (*os.File, error) { return nil, errUnavailable }
func ensureChildDir(*os.File, string) error                 { return errUnavailable }
func stageTree(*os.File, Tree) error                        { return errUnavailable }
