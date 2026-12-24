package main

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"

	"m31labs.dev/cicada/audioasset"
)

func TestRecoverSongRecipeUpload(t *testing.T) {
	address, client, _ := testApp(t)
	page := getPage(t, client, address+vocalPath)
	if !strings.Contains(page, `action="`+songRecipePath+`"`) || !strings.Contains(page, `name="print"`) {
		t.Fatal("vocal studio page is missing the recipe upload form")
	}
	token := tokenFromPage(t, page)
	wav, err := audioasset.WithRecipe(masterCheckTestWAV(), "foley", map[string]int{"take": 2})
	if err != nil {
		t.Fatal(err)
	}
	withoutRecipe := masterCheckTestWAV()
	for _, tc := range []struct {
		name       string
		wav        []byte
		token      string
		wantStatus int
		wantBody   string
	}{
		{name: "recover JSON settings", wav: wav, token: token, wantStatus: http.StatusOK, wantBody: `{"take":2}`},
		{name: "missing recipe", wav: withoutRecipe, token: token, wantStatus: http.StatusBadRequest},
		{name: "missing CSRF", wav: wav, wantStatus: http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			if err := form.WriteField("csrf_token", tc.token); err != nil {
				t.Fatal(err)
			}
			part, err := form.CreateFormFile("print", "session.wav")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write(tc.wav); err != nil {
				t.Fatal(err)
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
			request, err := http.NewRequest(http.MethodPost, address+songRecipePath, &body)
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Content-Type", form.FormDataContentType())
			request.Header.Set("Origin", address)
			response, err := client.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			result, err := io.ReadAll(response.Body)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != tc.wantStatus {
				t.Fatalf("upload status %d, want %d: %s", response.StatusCode, tc.wantStatus, result)
			}
			if tc.wantBody != "" && (response.Header.Get("Content-Type") != "application/json" || string(result) != tc.wantBody) {
				t.Fatalf("recovered recipe content type=%q body=%q, want application/json %q", response.Header.Get("Content-Type"), result, tc.wantBody)
			}
		})
	}
}
