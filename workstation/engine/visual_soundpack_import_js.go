//go:build js && wasm

package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"syscall/js"

	enginewasm "m31labs.dev/gosx/engine/wasm"
)

func mountVisualSoundpackImport(host enginewasm.Context) (enginewasm.Handle, error) {
	form := resolveMountTarget(host, "#visual-soundpack-import")
	if !workspacePresent(form) {
		return enginewasm.HandleFunc(func() {}), nil
	}
	elems := form.Get("elements")
	picker := elems.Get("pack")
	button := form.Call("querySelector", "button")
	status := form.Call("querySelector", "[role=\"status\"]")
	if !workspacePresent(picker) || !workspacePresent(button) || !workspacePresent(status) {
		return enginewasm.HandleFunc(func() {}), nil
	}
	maximum, _ := strconv.ParseFloat(workspaceAttr(form, "data-max-bytes"), 64)
	ctx, cancel := context.WithCancel(context.Background())
	importing := false

	var eb eventBinder
	eb.on(picker, "change", func(js.Value) {
		files := picker.Get("files")
		if files.Length() == 0 {
			button.Set("disabled", true)
			status.Set("textContent", "")
			return
		}
		tooBig := files.Index(0).Get("size").Float() > maximum
		button.Set("disabled", tooBig)
		if tooBig {
			status.Set("textContent", fmt.Sprintf("Choose a soundpack up to %g MiB.", maximum/(1024*1024)))
		} else {
			status.Set("textContent", "")
		}
	})
	eb.on(form, "submit", func(ev js.Value) {
		ev.Call("preventDefault")
		if button.Get("disabled").Bool() || importing {
			return
		}
		files := picker.Get("files")
		if files.Length() == 0 {
			return
		}
		file := files.Index(0)
		importing = true
		button.Set("disabled", true)
		picker.Set("disabled", true)
		status.Set("textContent", "Verifying the soundpack and its recordings…")

		action := workspaceString(form, "action")
		csrf := workspaceString(elems.Get("csrf_token"), "value")
		back := workspaceString(elems.Get("back"), "value")
		lib := elems.Get("library")
		keepLib := workspacePresent(lib) && lib.Get("checked").Bool()

		go func() {
			target, err := url.Parse(action)
			if err == nil {
				if keepLib {
					q := target.Query()
					q.Set("library", "1")
					target.RawQuery = q.Encode()
				}
				var resp js.Value
				resp, _, err = fetchJS(ctx, target.String(), methodPost, map[string]string{
					"Content-Type": "application/zip",
					"X-CSRF-Token": csrf,
				}, file)
				if err == nil {
					err = checkResponseOKJS(ctx, resp)
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				status.Set("textContent", err.Error())
				picker.Set("disabled", false)
				button.Set("disabled", false)
				importing = false
				return
			}
			if !studioNavigate(back) {
				status.Set("textContent", "Imported. Finish unsaved work before opening the pack.")
				picker.Set("disabled", false)
				button.Set("disabled", false)
				importing = false
			}
		}()
	})

	files := picker.Get("files")
	button.Set("disabled", files.Length() == 0 || files.Index(0).Get("size").Float() > maximum)

	return enginewasm.HandleFunc(func() {
		cancel()
		eb.releaseAll()
	}), nil
}
