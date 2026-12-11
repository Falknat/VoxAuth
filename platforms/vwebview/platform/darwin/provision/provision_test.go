package provision

import "testing"

// Профиль — CMS вокруг plist; разбору важен только plist внутри, поэтому
// мусор до и после него и изображает обёртку.
const sample = "\x30\x82junk<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
	`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Name</key><string>Messenger AdHoc</string>
	<key>TeamIdentifier</key><array><string>ABCDE12345</string></array>
	<key>ExpirationDate</key><date>2027-10-27T00:00:00Z</date>
	<key>Entitlements</key>
	<dict>
		<key>application-identifier</key><string>ABCDE12345.app.example.ios</string>
		<key>aps-environment</key><string>production</string>
		<key>get-task-allow</key><false/>
		<key>keychain-access-groups</key><array><string>ABCDE12345.*</string></array>
	</dict>
	<key>Version</key><integer>1</integer>
</dict>
</plist>` + "\x00\x01tail"

func TestParse(t *testing.T) {
	p, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Messenger AdHoc" || p.TeamID != "ABCDE12345" || p.AppID != "ABCDE12345.app.example.ios" {
		t.Fatalf("поля профиля: %+v", p)
	}
	if p.APSEnvironment != APSProduction || p.GetTaskAllow {
		t.Fatalf("среда APNs и get-task-allow: %+v", p)
	}
	if groups, ok := p.Entitlements["keychain-access-groups"].([]any); !ok || len(groups) != 1 {
		t.Fatalf("массив в правах: %#v", p.Entitlements["keychain-access-groups"])
	}
}

func TestParseNoPlist(t *testing.T) {
	if _, err := Parse([]byte("не профиль")); err == nil {
		t.Fatal("ожидали ошибку")
	}
}
