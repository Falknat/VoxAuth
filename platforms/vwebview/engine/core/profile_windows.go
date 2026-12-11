//go:build windows

package core

import (
	"os"

	"vwebview/engine/domain"
	"vwebview/platform/windows/com"
	"vwebview/platform/windows/webview2"
)

// Profile — своё окружение WebView2: процессы браузера, папка данных, ключи.
type Profile struct {
	app  *App
	opts ProfileOptions
	env  *com.Object
}

// NewProfile поднимает окружение. Процессы браузера запускаются с первым окном профиля и
// живут, пока жив хоть один из них; Close отпускает окружение.
func (a *App) NewProfile(o ProfileOptions) (p *Profile, err error) {
	if o.DataDir == "" {
		return nil, domain.ErrInvalid
	}
	if !a.sync(func() { p, err = a.createProfile(o) }) {
		return nil, domain.ErrClosed
	}
	return p, err
}

func (a *App) createProfile(o ProfileOptions) (*Profile, error) {
	if a.env == nil {
		return nil, domain.ErrClosed
	}
	if err := os.MkdirAll(o.DataDir, 0o755); err != nil {
		return nil, err
	}
	opts := webview2.NewOptions(o.BrowserArgs)
	defer opts.Release()
	env, err := a.newEnvironment(o.DataDir, opts.Ptr())
	if err != nil {
		return nil, err
	}
	return &Profile{app: a, opts: o, env: env}, nil
}

// SetProxies — в WebView2 прокси задаётся ключами окружения (--proxy-server), а не правилами.
func (p *Profile) SetProxies([]ProxyRule) error { return domain.ErrUnsupported }

// Close — окружение больше не нужно. Открытые окна профиля держат его сами, пока живы.
func (p *Profile) Close() {
	p.app.sync(func() {
		p.env.Release()
		p.env = nil
	})
}
