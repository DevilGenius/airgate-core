package bridge

import (
	"cmp"
	"encoding/base64"
	"io"
	"net/url"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol"
)

const pdfMIME = "application/pdf"

// Only portable PDF bytes and public-protocol URLs can cross providers. Never
// interpret a vendor file ID as a URL or fetch a remote document in the bridge.
func parsePDF(block object, role string) (irPart, error) {
	if role != "user" {
		return irPart{}, unsupported("document role")
	}
	p := irPart{Kind: kindFile, MediaType: pdfMIME}
	if block["type"] == "document" {
		src := obj(block["source"])
		p.Filename = str(block["title"])
		switch src["type"] {
		case "base64":
			if src["media_type"] != pdfMIME {
				return irPart{}, unsupported("document type")
			}
			p.Data = str(src["data"])
		case "url":
			p.URL = str(src["url"])
		default:
			return irPart{}, unsupported("document source")
		}
	} else {
		if block["type"] == "file" {
			block = obj(block["file"])
		}
		p.Filename, p.URL = str(block["filename"]), str(block["file_url"])
		data := str(block["file_data"])
		if block["file_id"] != nil || data != "" && p.URL != "" {
			return irPart{}, unsupported("file source")
		}
		if raw, ok := strings.CutPrefix(data, "data:application/pdf;base64,"); ok {
			p.Data = raw
		} else if data != "" && (isPDFName(p.Filename) || strings.HasPrefix(data, "JVBERi0")) {
			p.Data = data
		} else if u, err := url.Parse(p.URL); err != nil || !isPDFName(u.Path) && !isPDFName(p.Filename) {
			return irPart{}, unsupported("file type")
		}
	}
	if !p.portablePDF() {
		return irPart{}, unsupported("PDF source")
	}
	return p, nil
}

func isPDFName(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".pdf") }

func (p irPart) portablePDF() bool {
	if p.MediaType != pdfMIME {
		return false
	}
	if p.Data == "" {
		return validateImageURL(p.URL) == nil
	}
	_, err := io.Copy(io.Discard, base64.NewDecoder(base64.StdEncoding, strings.NewReader(p.Data)))
	return err == nil
}

// Return nil for existing placeholder-only media, including Chat's lack of a
// URL file block. Gemini handles its own native fileData/inlineData directly.
func (p irPart) pdfBlock(target protocol.ID) object {
	if !p.portablePDF() {
		return nil
	}
	switch target {
	case "messages":
		src := object{"type": "url", "url": p.URL}
		if p.Data != "" {
			src = object{"type": "base64", "media_type": pdfMIME, "data": p.Data}
		}
		doc := object{"type": "document", "source": src}
		if p.Filename != "" {
			doc["title"] = p.Filename
		}
		return doc
	case "responses", "chat":
		if p.Data == "" {
			if target == "chat" {
				return nil
			}
			return object{"type": "input_file", "file_url": p.URL}
		}
		name := cmp.Or(p.Filename, "document.pdf")
		if !isPDFName(name) {
			name += ".pdf"
		}
		file := object{"filename": name, "file_data": p.dataURI()}
		if target == "chat" {
			return object{"type": "file", "file": file}
		}
		file["type"] = "input_file"
		return file
	}
	return nil
}
