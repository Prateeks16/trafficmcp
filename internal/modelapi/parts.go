package modelapi

import (
	"cmp"
	"fmt"
	"strings"
)

// joinTexts returns the texts of all parts, with an empty line between them.
func joinTexts(parts []Part) string {
	var texts []string
	for _, part := range parts {
		if part.Text != "" {
			texts = append(texts, part.Text)
		}
	}
	return strings.Join(texts, "\n\n")
}

// firstText returns the first of these fields that has a text.
func firstText(o object, names ...string) string {
	for _, name := range names {
		if text := o.text(name); text != "" {
			return text
		}
	}
	return ""
}

// describe names what is no text, such as an image, without its data.
func describe(block object) string {
	kind := cmp.Or(block.text("type"), "unknown part")
	kind = strings.TrimSuffix(strings.TrimPrefix(kind, "input_"), "_url") // input_image and image_url are images
	// Anthropic has the data in a source, and OpenAI in a field with its name.
	inner := block.object("source")
	for _, name := range []string{"image_url", "file", "input_audio"} {
		if inner == nil {
			inner = block.object(name)
		}
	}
	if inner == nil {
		inner = block
	}
	details := []string{kind}
	if media := firstText(inner, "media_type", "format"); media != "" {
		details = append(details, media)
	}
	if name := firstText(inner, "filename", "title", "file_id"); name != "" {
		details = append(details, name)
	}
	address := firstText(inner, "url", "image_url", "file_url")
	data := cmp.Or(firstText(inner, "data", "file_data"), address)
	if address != "" && !strings.HasPrefix(address, "data:") {
		details = append(details, address)
	} else if data != "" {
		// Base64 needs 4 characters for 3 bytes.
		details = append(details, fmt.Sprintf("about %d KB", len(data)*3/4/1000))
	}
	return "[" + strings.Join(details, ", ") + "]"
}
