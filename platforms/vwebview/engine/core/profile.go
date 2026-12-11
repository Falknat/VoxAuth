package core

// ProfileOptions — своё окружение движка для окон с WindowOptions.Profile.
//
// Windows: отдельный набор процессов WebView2 со своей папкой данных и ключами. Две копии
// движка одну папку не делят — у каждого профиля своя DataDir.
//
// macOS: своё хранилище WebKit (куки, localStorage, кеш); процессы WebKit общие.
type ProfileOptions struct {
	// DataDir — Windows: папка данных окружения (обязательна).
	DataDir string
	// ID — macOS 14+: постоянное хранилище WebKit для этой строки. Пусто или macOS старше —
	// общее хранилище процесса.
	ID string
	// BrowserArgs — Windows: ключи движка через пробел (--proxy-server=…, --disk-cache-size=…).
	BrowserArgs string
}

// ProxyRule — SOCKS5 для адресов Domains (и их поддоменов). Profile.SetProxies, macOS 14+.
type ProxyRule struct {
	Host           string
	Port           int
	User, Password string
	Domains        []string
}
