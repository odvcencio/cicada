//go:build js && wasm

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"m31labs.dev/gosx/client/browser"
	"m31labs.dev/gosx/client/jsutil"
	audiohost "m31labs.dev/gosx/game/audio/host"
	"m31labs.dev/gosx/game/audio/worklet"
	"m31labs.dev/gosx/signal"
)

var studioWorkletStatus = signal.New(workletHostStatus{ModuleURL: studioWorkletModuleURL()})

// registerStudioWorklet loads GoSX's content-addressed gosx-wasm-audio
// processor module into host and records the load outcome in studioWorkletStatus.
func registerStudioWorklet(host *audiohost.HostJS) error {
	url := studioWorkletModuleURL()
	if err := host.AddWorkletModule(url); err != nil {
		studioWorkletStatus.Set(workletHostStatus{ModuleURL: url, Error: err.Error()})
		return err
	}
	cur := studioWorkletStatus.Get()
	cur.ModuleURL = url
	cur.Loaded = true
	cur.Error = ""
	studioWorkletStatus.Set(cur)
	return nil
}

// mountStudioWASMWorklet creates a GoSX WASM AudioWorklet node and keeps
// studioWorkletStatus synchronized with its processor messages and errors.
func mountStudioWASMWorklet(host *audiohost.HostJS, opts audiohost.WASMWorkletOptions) (*audiohost.WorkletNodeJS, error) {
	return mountStudioWASMWorkletWithReady(host, opts, nil)
}

func mountStudioWASMWorkletWithReady(host *audiohost.HostJS, opts audiohost.WASMWorkletOptions, onReady func(error)) (*audiohost.WorkletNodeJS, error) {
	node, err := host.NewWASMWorklet(opts)
	if err != nil {
		cur := studioWorkletStatus.Get()
		cur.Error = err.Error()
		studioWorkletStatus.Set(cur)
		if onReady != nil {
			onReady(err)
		}
		return nil, err
	}
	var mu sync.Mutex
	var state worklet.State
	var readyOnce sync.Once
	signalReady := func(readyErr error) {
		if onReady != nil {
			readyOnce.Do(func() { onReady(readyErr) })
		}
	}
	node.OnMessage(func(data js.Value) {
		ev := decodeWorkletEvent(data)
		mu.Lock()
		status, returnBuf := applyStudioWorkletEvent(&state, ev)
		mu.Unlock()
		if returnBuf {
			buf := data.Get("bytes")
			_ = node.PostMessage(map[string]any{"t": "b", "bytes": buf}, buf)
		}
		studioWorkletStatus.Set(status)
		switch ev.Type {
		case worklet.MsgReady:
			signalReady(nil)
		case worklet.MsgError:
			signalReady(errors.New(ev.Err))
		}
	})
	node.OnError(func(err error) {
		mu.Lock()
		status, _ := applyStudioWorkletEvent(&state, worklet.Event{Type: worklet.MsgError, Err: err.Error()})
		mu.Unlock()
		studioWorkletStatus.Set(status)
		signalReady(err)
	})
	return node, nil
}

func decodeWorkletEvent(data js.Value) worklet.Event {
	ev := worklet.Event{Type: data.Get("t").String()}
	switch ev.Type {
	case worklet.MsgMessage:
		ev.Frames = data.Get("f").Float()
	case worklet.MsgState:
		ev.Playing = data.Get("p").Bool()
	case worklet.MsgFault:
		ev.Fault = uint16(data.Get("a").Int())
	case worklet.MsgError, worklet.MsgReject:
		ev.Err = data.Get("e").String()
		if r := data.Get("r"); r.Type() == js.TypeString {
			ev.Request = r.String()
		}
	case worklet.MsgSwapped:
		if r := data.Get("r"); r.Type() == js.TypeString {
			ev.Request = r.String()
		}
	case worklet.MsgTiming:
		ev.Underruns = data.Get("u").Int()
		ev.MemoryBytes = data.Get("m").Int()
	}
	return ev
}

type browserWorkletController struct {
	mu               sync.Mutex
	host             *audiohost.HostJS
	sampleRate       int
	moduleRegistered bool
	modules          map[string]js.Value
	node             *audiohost.WorkletNodeJS
	flavor           string
	revision         string
}

var browserWorklet = &browserWorkletController{
	modules: make(map[string]js.Value),
}

// unlockFromGesture creates/resumes the AudioContext synchronously inside the
// browser user gesture so AudioWorklet playback can start cleanly.
func (c *browserWorkletController) unlockFromGesture() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.host == nil {
		host, err := audiohost.NewHostJS()
		if err != nil {
			return err
		}
		rate := int(host.SampleRate())
		if rate != 44_100 && rate != 48_000 && rate != 96_000 {
			_ = host.Close()
			host, err = audiohost.NewHostJSWithOptions(audiohost.HostOptions{SampleRate: 48_000})
			if err != nil {
				return err
			}
			rate = int(host.SampleRate())
			if rate == 0 {
				rate = 48_000
			}
		}
		c.host = host
		c.sampleRate = rate
	}
	return c.host.Resume()
}

func (c *browserWorkletController) handleTransportAction(ctx context.Context, action string) error {
	switch action {
	case "play", "resume":
		return c.startPlayback(ctx, action)
	case "pause", "stop", "home":
		return c.controlMounted(ctx, action)
	default:
		return fmt.Errorf("unsupported browser transport action %q", action)
	}
}

func (c *browserWorkletController) startPlayback(ctx context.Context, action string) error {
	if err := c.unlockFromGesture(); err != nil {
		c.recordError(err)
		return err
	}
	c.mu.Lock()
	host := c.host
	rate := c.sampleRate
	registered := c.moduleRegistered
	c.mu.Unlock()
	if host == nil {
		return errors.New("browser audio host unavailable")
	}
	if !registered {
		if err := registerStudioWorklet(host); err != nil {
			return err
		}
		c.mu.Lock()
		c.moduleRegistered = true
		c.mu.Unlock()
	}

	imgBytes, revision, flavor, err := fetchBrowserProjectImage(ctx, rate)
	if err != nil {
		c.recordError(err)
		return err
	}
	info, err := parseCIC1ImageInfo(imgBytes)
	if err != nil {
		c.recordError(err)
		return err
	}
	wasmURL := kernelWASMURLForFlavor(flavor)
	mod, err := c.compiledModule(ctx, host, wasmURL)
	if err != nil {
		c.recordError(err)
		return err
	}

	c.mu.Lock()
	node := c.node
	curFlavor := c.flavor
	curRevision := c.revision
	c.mu.Unlock()

	if node == nil || curFlavor != wasmURL {
		if node != nil {
			_ = node.Close()
		}
		readyCh := make(chan error, 1)
		mounted, mountErr := mountStudioWASMWorkletWithReady(host, audiohost.WASMWorkletOptions{
			Module:  mod,
			Image:   imgBytes,
			Backend: studioWorkletBackend(),
			Info:    info,
			ID:      revision,
		}, func(readyErr error) {
			select {
			case readyCh <- readyErr:
			default:
			}
		})
		if mountErr != nil {
			c.recordError(mountErr)
			return mountErr
		}
		mounted.Connect(host.Destination())
		select {
		case readyErr := <-readyCh:
			if readyErr != nil {
				_ = mounted.Close()
				c.recordError(readyErr)
				return readyErr
			}
		case <-time.After(15 * time.Second):
			_ = mounted.Close()
			err := errors.New("browser AudioWorklet timed out waiting for reactor initialization")
			c.recordError(err)
			return err
		case <-ctx.Done():
			_ = mounted.Close()
			return ctx.Err()
		}
		c.mu.Lock()
		c.node = mounted
		c.flavor = wasmURL
		c.revision = revision
		c.mu.Unlock()
		node = mounted
	} else if curRevision != revision {
		if err := swapWorkletImage(node, imgBytes, info, revision); err != nil {
			c.recordError(err)
			return err
		}
		c.mu.Lock()
		c.revision = revision
		c.mu.Unlock()
	}

	batch, err := encodeWorkletTransportCommand(action)
	if err != nil {
		c.recordError(err)
		return err
	}
	if err := postWorkletCommands(node, batch); err != nil {
		c.recordError(err)
		return err
	}
	reportBrowserAudioStatus(ctx, true, rate)
	return nil
}

func (c *browserWorkletController) controlMounted(ctx context.Context, action string) error {
	c.mu.Lock()
	node := c.node
	c.mu.Unlock()
	if node != nil {
		batch, err := encodeWorkletTransportCommand(action)
		if err != nil {
			c.recordError(err)
			return err
		}
		if err := postWorkletCommands(node, batch); err != nil {
			c.recordError(err)
			return err
		}
	}
	if action == "pause" || action == "stop" {
		reportBrowserAudioStatus(ctx, false, 0)
	}
	return nil
}

func (c *browserWorkletController) refreshImageIfMounted(ctx context.Context) {
	c.mu.Lock()
	node := c.node
	rate := c.sampleRate
	curRevision := c.revision
	c.mu.Unlock()
	if node == nil || rate == 0 {
		return
	}
	imgBytes, revision, _, err := fetchBrowserProjectImage(ctx, rate)
	if err != nil || revision == curRevision {
		return
	}
	info, err := parseCIC1ImageInfo(imgBytes)
	if err != nil {
		return
	}
	if err := swapWorkletImage(node, imgBytes, info, revision); err == nil {
		c.mu.Lock()
		c.revision = revision
		c.mu.Unlock()
	}
}

func (c *browserWorkletController) compiledModule(ctx context.Context, host *audiohost.HostJS, wasmURL string) (js.Value, error) {
	c.mu.Lock()
	if mod, ok := c.modules[wasmURL]; ok {
		c.mu.Unlock()
		return mod, nil
	}
	c.mu.Unlock()

	wasmBytes, _, err := fetchBinaryResource(ctx, wasmURL, 16<<20)
	if err != nil {
		return js.Undefined(), err
	}
	mod, err := host.CompileWASM(wasmBytes)
	if err != nil {
		return js.Undefined(), err
	}
	c.mu.Lock()
	c.modules[wasmURL] = mod
	c.mu.Unlock()
	return mod, nil
}

func (c *browserWorkletController) recordError(err error) {
	if err == nil {
		return
	}
	cur := studioWorkletStatus.Get()
	cur.Error = err.Error()
	studioWorkletStatus.Set(cur)
}

func (c *browserWorkletController) close() {
	c.mu.Lock()
	node := c.node
	host := c.host
	c.node = nil
	c.host = nil
	c.moduleRegistered = false
	c.flavor = ""
	c.revision = ""
	c.modules = make(map[string]js.Value)
	c.mu.Unlock()
	if node != nil {
		_ = node.Close()
	}
	if host != nil {
		_ = host.Close()
	}
}

func swapWorkletImage(node *audiohost.WorkletNodeJS, imgBytes []byte, info worklet.ImageInfo, revision string) error {
	buf := jsutil.NewUint8ArrayFromBytes(imgBytes).Get("buffer")
	return node.PostMessage(map[string]any{
		"t": "i",
		"i": buf,
		"r": revision,
		"info": map[string]any{
			"tempoMilli":           info.TempoMilli,
			"requiredCapabilities": float64(info.RequiredCapabilities),
		},
	}, buf)
}

func postWorkletCommands(node *audiohost.WorkletNodeJS, batch []byte) error {
	u8 := jsutil.NewUint8ArrayFromBytes(batch)
	return node.PostMessage(map[string]any{
		"t":     "c",
		"bytes": u8,
	}, u8.Get("buffer"))
}

func fetchBrowserProjectImage(ctx context.Context, rate int) (bytes []byte, revision, flavor string, err error) {
	path := "/api/audio/image?rate=" + strconv.Itoa(rate)
	body, headers, err := fetchBinaryResource(ctx, path, 8<<20)
	if err != nil {
		return nil, "", "", err
	}
	return body, headers["X-Cicada-Revision"], headers["X-Cicada-Kernel-Flavor"], nil
}

func fetchBinaryResource(ctx context.Context, path string, limit int) ([]byte, map[string]string, error) {
	origin := js.Global().Get("location").Get("origin").String()
	callCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	call, err := startNativeFetch(callCtx, browser.FetchRequest{URL: origin + path, Method: methodGet})
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if callCtx.Err() != nil {
			call.abort()
		}
	}()
	body, err := call.readBody(limit)
	if err != nil {
		return nil, nil, err
	}
	if limit > 0 && len(body) > limit {
		return nil, nil, fmt.Errorf("response from %s exceeds %d bytes", path, limit)
	}
	status := call.response.Get("status").Int()
	if status < 200 || status >= 300 {
		var failure struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return nil, nil, errors.New(failure.Error)
		}
		msg := strings.TrimSpace(string(body))
		if msg == "" {
			msg = fmt.Sprintf("%s returned status %d", path, status)
		}
		return nil, nil, errors.New(msg)
	}
	headers := map[string]string{}
	respHeaders := call.response.Get("headers")
	for _, name := range []string{"X-Cicada-Revision", "X-Cicada-Kernel-Flavor"} {
		if val := respHeaders.Call("get", name); val.Type() == js.TypeString {
			headers[name] = val.String()
		}
	}
	return body, headers, nil
}

func reportBrowserAudioStatus(ctx context.Context, playing bool, sampleRate int) {
	body, err := json.Marshal(struct {
		Playing    bool `json:"playing"`
		SampleRate int  `json:"sampleRate"`
	}{Playing: playing, SampleRate: sampleRate})
	if err != nil {
		return
	}
	headers := map[string]string{"Content-Type": "application/json"}
	if csrf := currentStudioCSRF(); csrf != "" {
		headers["X-CSRF-Token"] = csrf
	}
	reqCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	_, _ = nativeRequest{
		Method:  methodPost,
		Path:    "/api/transport/browser-audio",
		Body:    body,
		Headers: headers,
		Timeout: 4 * time.Second,
		Limit:   4096,
	}.do(reqCtx)
}

func currentStudioCSRF() string {
	if shellUI != nil && shellUI.props.CSRF != "" {
		return shellUI.props.CSRF
	}
	doc := js.Global().Get("document")
	if input := doc.Call("querySelector", "input[name='csrf_token']"); workspacePresent(input) {
		return input.Get("value").String()
	}
	return ""
}
