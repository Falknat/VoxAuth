//go:build !windows && !(darwin && arm64) && !(linux && (amd64 || arm64))

package system

import (
	"encoding/json"

	"vwebview/engine/domain"
)

func OpenURL(string) error                       { return domain.ErrUnsupported }
func Reveal(string) error                        { return domain.ErrUnsupported }
func Ask(uintptr, string, string) bool           { return false }
func SaveFile(SaveOptions) (string, bool)        { return "", false }
func Protect([]byte) ([]byte, error)             { return nil, domain.ErrUnsupported }
func Unprotect([]byte) ([]byte, error)           { return nil, domain.ErrUnsupported }
func AutostartEnabled(string) bool               { return false }
func SetAutostart(string, bool, ...string) error { return domain.ErrUnsupported }
func RegisterScheme(string, string) error        { return domain.ErrUnsupported }
func UnregisterScheme(string) error              { return domain.ErrUnsupported }
func IdleSeconds() int                           { return 0 }
func OSVersion() Version                         { return Version{} }
func WaitProcess(int, uint32) bool               { return true }
func PrivacyStatus(string) string                { return PrivacyUnknown }
func RequestNotifications() string               { return PrivacyUnknown }
func Notify(string, string, string) error        { return domain.ErrUnsupported }
func WatchNotifications(func(json.RawMessage))   {}
func SetBadge(int)                               {}
func RemoveDelivered([]string)                   {}
func OpenPrivacySettings(string) error           { return domain.ErrUnsupported }
