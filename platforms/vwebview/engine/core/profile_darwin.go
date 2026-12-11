//go:build darwin && arm64 && !vwvios

package core

import (
	"strconv"
	"sync"

	"vwebview/engine/domain"
	"vwebview/platform/darwin/objc"
)

// Profile — своё хранилище WebKit (macOS 14+). На старших системах хранилище общее, а прокси
// недоступны.
type Profile struct {
	app   *App
	store objc.ID
}

// NewProfile — хранилище по ProfileOptions.ID; DataDir и BrowserArgs здесь не нужны.
func (a *App) NewProfile(o ProfileOptions) (p *Profile, err error) {
	if !a.sync(func() {
		p = &Profile{app: a, store: dataStore(o.ID).Retain()}
	}) {
		return nil, domain.ErrClosed
	}
	return p, nil
}

var (
	nwOnce                              sync.Once
	fnEndpointHost, fnProxySocks        uintptr
	fnProxyUserPass, fnProxyMatchDomain uintptr
)

func loadNetwork() {
	nwOnce.Do(func() {
		lib := objc.Framework("Network")
		fnEndpointHost = objc.Symbol(lib, "nw_endpoint_create_host")
		fnProxySocks = objc.Symbol(lib, "nw_proxy_config_create_socksv5")
		fnProxyUserPass = objc.Symbol(lib, "nw_proxy_config_set_username_and_password")
		fnProxyMatchDomain = objc.Symbol(lib, "nw_proxy_config_add_match_domain")
	})
}

// SetProxies — SOCKS5 по доменам: адреса из Domains (и их поддомены) идут через свой прокси,
// остальные — напрямую. Действует на новые соединения. macOS 14+, иначе ErrUnsupported
// (пустой список — ничего не делает).
func (p *Profile) SetProxies(rules []ProxyRule) (err error) {
	if !p.app.sync(func() { err = p.setProxies(rules) }) {
		return domain.ErrClosed
	}
	return err
}

func (p *Profile) setProxies(rules []ProxyRule) error {
	if p.store == 0 || !p.store.Responds("setProxyConfigurations:") {
		if len(rules) == 0 {
			return nil
		}
		return domain.ErrUnsupported
	}
	loadNetwork()
	if fnEndpointHost == 0 || fnProxySocks == 0 || fnProxyUserPass == 0 || fnProxyMatchDomain == 0 {
		return domain.ErrUnsupported
	}
	items := make([]objc.ID, 0, len(rules))
	for _, r := range rules {
		ep := objc.ID(objc.Call(fnEndpointHost, objc.CStr(r.Host), objc.CStr(strconv.Itoa(r.Port))).R0)
		if ep == 0 {
			continue
		}
		cfg := objc.ID(objc.Call(fnProxySocks, ep).R0)
		ep.Release()
		if cfg == 0 {
			continue
		}
		if r.User != "" {
			objc.Call(fnProxyUserPass, cfg, objc.CStr(r.User), objc.CStr(r.Password))
		}
		for _, d := range r.Domains {
			objc.Call(fnProxyMatchDomain, cfg, objc.CStr(d))
		}
		items = append(items, cfg)
	}
	p.store.Send("setProxyConfigurations:", objc.Array(items...))
	for _, c := range items {
		c.Release()
	}
	return nil
}

func (p *Profile) Close() {
	p.app.sync(func() {
		p.store.Release()
		p.store = 0
	})
}
