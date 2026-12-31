package relay

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"slices"
	"strings"
)

type formBody struct {
	boundary string
	raw      []byte
	parts    int
}

var errFormLayout = errors.New("the form body is not complete")

// formBoundary is the boundary of a multipart/form-data content type; "" for
// any other content type.
func formBoundary(contentType string) string {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.EqualFold(mediaType, "multipart/form-data") {
		return ""
	}
	return params["boundary"]
}

// mapFormModel replaces the model field without re-encoding the uploaded
// files, multipart headers or other fields. A request using the endpoint's
// default model may not have a model part yet.
func mapFormModel(contentType string, raw []byte, model string) ([]byte, error) {
	boundary := formBoundary(contentType)
	if boundary == "" || strings.ContainsAny(model, "\r\n") {
		return nil, errFormLayout
	}
	form := &formBody{boundary: boundary, raw: raw}
	reader := multipart.NewReader(bytes.NewReader(raw), boundary)
	modelPart := -1
	for ; ; form.parts++ {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if part.FormName() == "model" {
			if modelPart >= 0 || part.FileName() != "" || part.Header.Get("Content-Transfer-Encoding") != "" {
				return nil, errors.New("expected a single unencoded model field")
			}
			modelPart = form.parts
		}
	}
	first, newline, segments, err := form.segments()
	if err != nil {
		return nil, err
	}
	delimiter := append(slices.Clone(newline), "--"+boundary...)
	if modelPart == -1 {
		field := bytes.Join([][]byte{nil, []byte(`Content-Disposition: form-data; name="model"`), nil, []byte(model)}, newline)
		segments = slices.Insert(segments, len(segments)-1, field)
	} else {
		segment := segments[modelPart+1]
		start, err := contentStart(segment, newline)
		if err != nil {
			return nil, err
		}
		segments[modelPart+1] = append(segment[:start:start], model...)
	}
	rebuilt := bytes.Join(segments, delimiter)
	return append(slices.Clone(raw[:first]), rebuilt[len(newline):]...), nil
}

func (f *formBody) segments() (int, []byte, [][]byte, error) {
	// The first delimiter starts a line; its line break is the body's.
	dashBoundary := []byte("--" + f.boundary)
	first := -1
	for offset := 0; first < 0; {
		index := bytes.Index(f.raw[offset:], dashBoundary)
		if index < 0 {
			return 0, nil, nil, errFormLayout
		}
		if index += offset; index == 0 || f.raw[index-1] == '\n' {
			first = index
		}
		offset = index + 1
	}
	lineEnd := bytes.IndexByte(f.raw[first:], '\n')
	if lineEnd < 0 {
		return 0, nil, nil, errFormLayout
	}
	newline := []byte("\r\n")
	if lineEnd == 0 || f.raw[first+lineEnd-1] != '\r' {
		newline = []byte("\n")
	}
	// A part runs from the end of one delimiter to the start of the next:
	// the rest of the delimiter line, the headers, a blank line, the content.
	// Segment 0 is empty, before the first delimiter. The segments are
	// slices of the raw body, not a copy.
	delimiter := append(slices.Clone(newline), dashBoundary...)
	segments := append([][]byte{nil}, bytes.Split(f.raw[first:], delimiter)...)
	segments[1] = segments[1][len(dashBoundary):]
	if len(segments) != f.parts+2 || !bytes.HasPrefix(segments[len(segments)-1], []byte("--")) {
		return 0, nil, nil, errFormLayout
	}
	return first, newline, segments, nil
}

// contentStart is the offset of a part's content in its segment: past the
// rest of the delimiter line, the headers and the blank line after them.
func contentStart(segment, newline []byte) (int, error) {
	start := bytes.Index(segment, newline)
	if start < 0 {
		return 0, errFormLayout
	}
	if bytes.HasPrefix(segment[start+len(newline):], newline) {
		return start + 2*len(newline), nil
	}
	blankLine := append(slices.Clone(newline), newline...)
	if headersEnd := bytes.Index(segment[start:], blankLine); headersEnd >= 0 {
		return start + headersEnd + len(blankLine), nil
	}
	return 0, errFormLayout
}
