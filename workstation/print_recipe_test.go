package main

import (
	"net/http/httptest"
	"strings"
	"testing"

	"m31labs.dev/gosx"
)

func TestRecoverSongRecipeFormIsNativeMultipartUpload(t *testing.T) {
	html := gosx.RenderHTML(recoverSongRecipeForm(httptest.NewRequest("GET", "/studio", nil)))
	for _, want := range []string{`action="` + songRecipePath + `"`, `method="post"`, `enctype="multipart/form-data"`, `name="csrf_token"`, `name="print"`, `type="file"`, `data-gosx-native`} {
		if !strings.Contains(html, want) {
			t.Errorf("recipe recovery form missing %q: %s", want, html)
		}
	}
	if strings.Contains(html, "<script") {
		t.Fatalf("recipe recovery form must not require JavaScript: %s", html)
	}
}
