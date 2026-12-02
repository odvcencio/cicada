module m31labs.dev/cicada/workstation

go 1.26

toolchain go1.27.3

tool m31labs.dev/gosx/cmd/gosx

require (
	github.com/andybalholm/brotli v1.2.4
	github.com/gorilla/websocket v1.5.3
	golang.org/x/net v0.52.0
	golang.org/x/sys v0.47.0
	m31labs.dev/cicada v0.0.0-00010101000000-000000000000
	m31labs.dev/gosx v0.61.0
	m31labs.dev/gosx/editor v0.19.11
)

require (
	github.com/chromedp/cdproto v0.0.0-20260321001828-e3e3800016bc // indirect
	github.com/chromedp/chromedp v0.15.1 // indirect
	github.com/chromedp/sysutil v1.1.0 // indirect
	github.com/ebitengine/purego v0.11.0 // indirect
	github.com/evanw/esbuild v0.28.1 // indirect
	github.com/fsnotify/fsnotify v1.9.0 // indirect
	github.com/go-json-experiment/json v0.0.0-20260214004413-d219187c3433 // indirect
	github.com/gobwas/httphead v0.1.0 // indirect
	github.com/gobwas/pool v0.2.1 // indirect
	github.com/gobwas/ws v1.4.0 // indirect
	github.com/icza/bitio v1.1.0 // indirect
	github.com/mewkiz/flac v1.0.14 // indirect
	github.com/mewkiz/pkg v0.0.0-20250417130911-3f050ff8c56d // indirect
	github.com/mewpkg/term v0.0.0-20241026122259-37a80af23985 // indirect
	github.com/odvcencio/gotreesitter v0.56.0 // indirect
	github.com/orisano/pixelmatch v0.0.0-20220722002657-fb0b55479cde // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	golang.org/x/image v0.38.0 // indirect
	golang.org/x/mod v0.33.0 // indirect
	golang.org/x/sync v0.20.0 // indirect
	golang.org/x/tools v0.42.0 // indirect
	m31labs.dev/prism v0.1.3 // indirect
	m31labs.dev/selena v0.6.1-0.20261118153911-ea402fd4ab7d // indirect
	m31labs.dev/turboquant v0.2.1 // indirect
)

replace m31labs.dev/cicada => ..

// Published capture backend with explicit input authorization.
replace m31labs.dev/tymbal => github.com/jvcencio/tymbal v0.0.0-20261018235149-d90b3551827b

replace m31labs.dev/gosx/editor => github.com/odvcencio/gosx/editor v0.19.12-0.20261021030221-303188b38bc6
