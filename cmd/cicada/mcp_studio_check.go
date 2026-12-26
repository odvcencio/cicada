package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"m31labs.dev/cicada/internal/studiohttp"
)

type studioCheckDocument struct {
	studiohttp.FileCheckResult
	IssueCount int    `json:"issue_count"`
	NextPage   string `json:"next_page,omitempty"`
}

func mcpStudioCheckFile(arguments json.RawMessage) (any, bool) {
	const schema = studiohttp.FileCheckSchema
	var in struct {
		studioTarget
		File   string  `json:"file"`
		Source *string `json:"source"`
		Page   string  `json:"page"`
	}
	if err := mcpArguments(arguments, &in); err != nil {
		return mcpRefusal(schema, "usage", err)
	}
	if in.File == "" || in.Source == nil || len(*in.Source) > 2<<20 {
		return mcpRefusal(schema, "usage", errors.New("file and source up to 2 MiB are required"))
	}
	base, code, err := in.connect()
	if err != nil {
		return mcpRefusal(schema, code, err)
	}
	request := studiohttp.FileCheck{Version: 1, File: in.File, Source: in.Source}
	status, _, data, err := studioBridgeDo(http.MethodPost, base, "/api/files/check", "", request)
	if err != nil {
		return mcpRefusal(schema, "studio_unreachable", err)
	}
	if status != http.StatusOK {
		return studioBridgeError(schema, status, data)
	}
	var reply studiohttp.FileCheckResult
	if err := json.Unmarshal(data, &reply); err != nil || reply.Schema != schema || reply.File != in.File || reply.Issues == nil {
		return mcpRefusal(schema, "invalid_response", errors.New("expected a file check for this project file"))
	}
	result := studioCheckDocument{FileCheckResult: reply, IssueCount: len(reply.Issues)}
	if err := result.pageIssues(in.Page, *in.Source, data); err != nil {
		return mcpRefusal(schema, "usage", err)
	}
	return result, false
}

// Return complete issues, never part of a message. Bind each page to the
// draft and the checked result, including changes to other project files.
func (c *studioCheckDocument) pageIssues(page, source string, reply []byte) error {
	cursor := func(at int) string {
		h := sha256.New()
		fmt.Fprintf(h, "%d %d\n", at, len(source))
		io.WriteString(h, source)
		h.Write(reply)
		return fmt.Sprintf("%d:%x", at, h.Sum(nil))
	}
	start := 0
	if page != "" {
		n, _, _ := strings.Cut(page, ":")
		at, err := strconv.Atoi(n)
		if err != nil || at <= 0 || at >= len(c.Issues) || cursor(at) != page {
			return errors.New("page does not match the draft or diagnostics. Repeat the check without page")
		}
		start = at
	}
	end := min(start+100, len(c.Issues))
	for end > start+1 {
		encoded, err := json.Marshal(c.Issues[start:end])
		if err != nil {
			return err
		}
		if len(encoded) <= mcpResultCap-8192 {
			break
		}
		end = start + (end-start)/2
	}
	if end < len(c.Issues) {
		c.NextPage = cursor(end)
	}
	c.Issues = c.Issues[start:end]
	return nil
}
