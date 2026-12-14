package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"

	"github.com/DevilGenius/airgate-sdk/protocol/generation"
)

// Images edits use the same JSON execution contract for HTTP uploads and
// inline inputs. No temporary files, remote downloads or forwarded filenames.
func nativeImageEditJSON(body []byte, boundary string) ([]byte, error) {
	bad := errors.New("invalid image edit form")
	if boundary == "" {
		return nil, bad
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	fields := map[string]any{}
	var images []string
	remaining := generation.MaxMediaBody
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, bad
		}
		name := part.FormName()
		if name == "image[]" {
			name = "image"
		}
		if name == "" || fields[name] != nil || len(fields) > 32 || len(images) >= 16 && name == "image" {
			return nil, bad
		}
		data, err := io.ReadAll(part)
		if err != nil || len(data) == 0 {
			return nil, bad
		}
		switch name {
		case "image", "mask":
			mimeType := http.DetectContentType(data)
			switch mimeType {
			case "image/png", "image/jpeg", "image/webp", "image/gif":
			default:
				return nil, bad
			}
			remaining -= base64.StdEncoding.EncodedLen(len(data))
			if remaining < 0 {
				return nil, &http.MaxBytesError{Limit: generation.MaxMediaBody}
			}
			ref := "data:" + mimeType + ";base64," + base64.StdEncoding.EncodeToString(data)
			if name == "mask" {
				fields[name] = ref
			} else {
				images = append(images, ref)
			}
		case "n":
			fields[name], err = strconv.Atoi(strings.TrimSpace(string(data)))
		case "stream":
			fields[name], err = strconv.ParseBool(strings.TrimSpace(string(data)))
		default:
			if part.FileName() != "" || len(data) > 1<<20 {
				return nil, bad
			}
			fields[name] = string(data)
		}
		if err != nil {
			return nil, bad
		}
	}
	if len(images) == 0 {
		return nil, bad
	}
	fields["image"] = images
	return json.Marshal(fields)
}
