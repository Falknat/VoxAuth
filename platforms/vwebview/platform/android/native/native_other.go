//go:build !linux

package native

var closeFD = func(int) {}

func setNonblock(int) {}

// Dial — прокладка бывает только на Android.
func Dial() (*Conn, error) { return nil, ErrUnsupported }
