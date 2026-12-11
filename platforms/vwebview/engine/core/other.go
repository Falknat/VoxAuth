//go:build !windows && !(darwin && arm64) && !(linux && (amd64 || arm64))

package core

import (
	"image"
	"net/http"

	"vwebview/engine/domain"
)

// Заглушки для систем, где окна ещё не реализованы: пакет собирается везде,
// а New честно отвечает ErrUnsupported.

type App struct{}

type Window struct{}

type Tray struct{}

func RuntimeVersion() (string, error) { return "", domain.ErrUnsupported }
func New(AppOptions) (*App, error)    { return nil, domain.ErrUnsupported }
func WorkArea() domain.Rect           { return domain.Rect{} }

func (a *App) Run()                                     {}
func (a *App) Quit()                                    {}
func (a *App) Dispatch(func()) bool                     { return false }
func (a *App) Version() string                          { return "" }
func (a *App) RegisterPush() error                      { return domain.ErrUnsupported }
func (a *App) NewWindow(WindowOptions) (*Window, error) { return nil, domain.ErrUnsupported }
func (a *App) NewTray(TrayOptions) (*Tray, error)       { return nil, domain.ErrUnsupported }

func (w *Window) Native() uintptr                { return 0 }
func (w *Window) Navigate(string)                {}
func (w *Window) SetHTML(string)                 {}
func (w *Window) Reload()                        {}
func (w *Window) URL() string                    { return "" }
func (w *Window) Eval(string)                    {}
func (w *Window) AddInit(string) error           { return domain.ErrUnsupported }
func (w *Window) Bind(string, domain.BindFunc)   {}
func (w *Window) Unbind(string)                  {}
func (w *Window) Emit(string, any) error         { return domain.ErrUnsupported }
func (w *Window) Serve(string, http.Handler)     {}
func (w *Window) OpenDevTools()                  {}
func (w *Window) SetZoom(float64)                {}
func (w *Window) SetTitle(string)                {}
func (w *Window) Show()                          {}
func (w *Window) ShowInactive()                  {}
func (w *Window) Hide()                          {}
func (w *Window) Focus()                         {}
func (w *Window) Minimize()                      {}
func (w *Window) Maximize()                      {}
func (w *Window) Restore()                       {}
func (w *Window) IsMaximized() bool              { return false }
func (w *Window) IsMinimized() bool              { return false }
func (w *Window) IsVisible() bool                { return false }
func (w *Window) IsFocused() bool                { return false }
func (w *Window) Center()                        {}
func (w *Window) Bounds() domain.Rect            { return domain.Rect{} }
func (w *Window) SetBounds(domain.Rect)          {}
func (w *Window) SetSize(int, int)               {}
func (w *Window) SetPosition(int, int)           {}
func (w *Window) SetAlwaysOnTop(bool)            {}
func (w *Window) SetCoverMenuBar(bool)           {}
func (w *Window) SetBackdrop(string) bool        { return false }
func (w *Window) SetFullscreen(bool)             {}
func (w *Window) IsFullscreen() bool             { return false }
func (w *Window) SetSpace(bool)                  {}
func (w *Window) InSpace() bool                  { return false }
func (w *Window) SetIcon(image.Image)            {}
func (w *Window) SetOverlay(image.Image, string) {}
func (w *Window) Flash()                         {}
func (w *Window) Close()                         {}
func (w *Window) Destroy()                       {}

func (t *Tray) SetIcon(image.Image) {}
func (t *Tray) SetTooltip(string)   {}
func (t *Tray) SetMenu([]MenuItem)  {}
func (t *Tray) Remove()             {}
func (t *Tray) Destroy()            {}
