//go:build !windows && !(darwin && arm64 && !vwvios)

package core

import (
	"time"

	"vwebview/engine/domain"
)

// Профили и встраивание — только Windows и macOS.

type Profile struct{}

func (a *App) NewProfile(ProfileOptions) (*Profile, error) { return nil, domain.ErrUnsupported }
func (p *Profile) SetProxies([]ProxyRule) error            { return domain.ErrUnsupported }
func (p *Profile) Close()                                  {}

func (w *Window) SetFrame(int, int, int, int) {}
func (w *Window) SetParent(uintptr)           {}
func (w *Window) ParentMoved()                {}
func (w *Window) GoBack()                     {}
func (w *Window) GoForward()                  {}
func (w *Window) CanGoBack() bool             { return false }
func (w *Window) BrowserPID() int             { return 0 }

func (w *Window) Capture(time.Duration) ([]byte, error) { return nil, domain.ErrUnsupported }
