module m31labs.dev/cicada/workstation

go 1.26.0

toolchain go1.27.3

tool m31labs.dev/gosx/cmd/gosx

require (
	github.com/andybalholm/brotli v1.2.7
	github.com/evanw/esbuild v0.28.1
	github.com/gorilla/websocket v1.5.3
	golang.org/x/net v0.64.0
	golang.org/x/sys v0.50.0
	m31labs.dev/cicada v0.0.0-00010101000000-000000000000
	m31labs.dev/gosx v0.70.1-0.20261226100101-c898685e08e5
	m31labs.dev/gosx/editor v0.19.12-0.20261226100101-c898685e08e5
)

require (
	github.com/chromedp/cdproto v0.0.0-20260321001828-e3e3800016bc // indirect
	github.com/chromedp/chromedp v0.15.1 // indirect
	github.com/chromedp/sysutil v1.1.0 // indirect
	github.com/ebitengine/purego v0.11.0 // indirect
	github.com/foobaz/go-zopfli v0.0.0-20260611111302-2b73a4c8c2e9 // indirect
	github.com/fsnotify/fsnotify v1.9.0 // indirect
	github.com/go-json-experiment/json v0.0.0-20260214004413-d219187c3433 // indirect
	github.com/gobwas/httphead v0.1.0 // indirect
	github.com/gobwas/ws v1.5.0 // indirect
	github.com/icza/bitio v1.1.0 // indirect
	github.com/mewkiz/flac v1.0.14 // indirect
	github.com/mewkiz/pkg v0.0.0-20250417130911-3f050ff8c56d // indirect
	github.com/mewpkg/term v0.0.0-20241026122259-37a80af23985 // indirect
	github.com/odvcencio/gotreesitter v1.0.0-rc.4.0.20261224103712-af445dde67b2 // indirect
	github.com/orisano/pixelmatch v0.0.0-20220722002657-fb0b55479cde // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/tdewolff/minify/v2 v2.24.13 // indirect
	github.com/tdewolff/parse/v2 v2.8.12 // indirect
	golang.org/x/image v0.45.0 // indirect
	golang.org/x/mod v0.33.0 // indirect
	golang.org/x/sync v0.20.0 // indirect
	golang.org/x/tools v0.42.0 // indirect
	m31labs.dev/elio v0.6.1-0.20261203104104-6e60fc0d34de // indirect
	m31labs.dev/prism v0.1.3 // indirect
	m31labs.dev/selena v0.10.1-0.20261221173005-13b0713d329d // indirect
	m31labs.dev/turboquant v0.2.1 // indirect
)

replace m31labs.dev/cicada => ..

// Published capture backend with explicit input authorization.
replace m31labs.dev/tymbal => github.com/jvcencio/tymbal v0.0.0-20261018235149-d90b3551827b

// Keep Studio's score parser compatible with existing kits and chord pitches.
// Newer release candidates recover different trees for these scores.
replace github.com/odvcencio/gotreesitter => github.com/odvcencio/gotreesitter v0.56.0
