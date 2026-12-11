//go:build !linux && !windows && !darwin

package service

import "errors"

var errUnsupported = errors.New("служба на этой системе не поддерживается: запускайте сервер без аргументов")

func Start([]string) error { return errUnsupported }
func Stop() error          { return errUnsupported }
func Restart() error       { return errUnsupported }
