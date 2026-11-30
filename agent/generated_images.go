/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

// Agency
// License: MIT

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
	"github.com/h2non/filetype"
	"go.bison9.com/agent/hook"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/constants"
	"go.bison9.com/agency/fileutil"
	"go.bison9.com/agency/logger"
	"go.bison9.com/agency/tools"
	"go.bison9.com/agency/utils"
)

// generatedImagesDir is where a model's generated images are saved, under a
// folder per day, relative to the agent's workspace (a clone's is its
// source's, as for its file tools).
const generatedImagesDir = "files/generated"

// imageResult is what became of one generated image.
type imageResult struct {
	// reply is the line the turn's reply carries about the image; empty when
	// the image itself reached the chat.
	reply string
	// note is what the model is told about it, kept in its conversation.
	note string
}

// turnImages handles the images a turn's model generates: it is the
// AfterModel callback that saves and delivers them (newTurnHooks).
type turnImages struct {
	al    *AgentLoop
	agent *AgentInstance
	opts  processOptions
	// model is the turn's model, named in the log.
	model string
}

// afterModel saves and delivers the images of one model response, in order:
// each image with data is saved in the agent's workspace and, when the turn
// answers a chat that can receive files, sent there through the
// msg_send_file path (SendFiles); an image given as a URL is never fetched,
// only named in the reply. What became of each is added to the response's
// notes (for the model) and reply lines (for the reply).
func (t *turnImages) afterModel(ctx context.Context, _ *hook.ModelInfo, resp *hook.ModelResponse) {
	for _, img := range resp.Response.Images {
		r := t.handleImage(ctx, img)
		resp.Notes = append(resp.Notes, r.note)
		if r.reply != "" {
			resp.ReplyLines = append(resp.ReplyLines, r.reply)
		}
	}
}

// handleImage handles one generated image and logs what became of it.
func (t *turnImages) handleImage(ctx context.Context, img spawnllm.GeneratedImage) imageResult {
	fields := map[string]any{"agent_id": t.agent.ID, "agent": t.agent.Label(), "model": t.model, "size": img.Size}
	if len(img.Data) == 0 {
		if len(img.URL) >= len("data:") && strings.EqualFold(img.URL[:len("data:")], "data:") {
			// Data the provider could not decode: nothing to save, and the
			// raw text is no use in a chat.
			fields["outcome"] = "not decodable"
			logger.InfoCF("agent", "Generated image", fields)
			line := "An image could not be read."
			return imageResult{reply: line, note: "[" + line + "]"}
		}
		url := capImageURL(img.URL)
		fields["outcome"] = "url"
		fields["url"] = url
		logger.InfoCF("agent", "Generated image", fields)
		line := "Image: " + url
		return imageResult{reply: line, note: line}
	}

	if t.agent.Spec.Fresh && !t.imageCanReachChat() {
		// A fresh temporary agent's workspace is deleted with it: a path
		// there is no use to whoever reads the reply.
		fields["outcome"] = "not kept, temporary agent"
		logger.InfoCF("agent", "Generated image", fields)
		line := fmt.Sprintf("An image was made but not kept: %s is a temporary agent.", t.agent.DisplayName())
		return imageResult{reply: line, note: "[" + line + "]"}
	}

	path, err := t.saveImage(img)
	if err != nil {
		fields["outcome"] = "not saved"
		fields["error"] = err.Error()
		logger.WarnCF("agent", "Generated image", fields)
		line := "An image could not be saved."
		return imageResult{reply: line, note: "[" + line + "]"}
	}
	fields["path"] = path

	outcome, r := t.deliverImage(ctx, img, path)
	fields["outcome"] = outcome
	logger.InfoCF("agent", "Generated image", fields)
	return r
}

// deliverImage sends a saved image to the turn's chat when it can go there,
// returning the outcome for the log and the result.
func (t *turnImages) deliverImage(ctx context.Context, img spawnllm.GeneratedImage, path string) (string, imageResult) {
	saved := "Image saved as " + path + "."
	channel, chatID := t.opts.Channel, t.opts.ChatID
	switch {
	case constants.RepliesToAgent(channel):
		// The reply goes to another agent, whose workspace is not this one.
		line := fmt.Sprintf("Image saved in %s's workspace as %s.", t.workspaceOwner(), path)
		return "saved", imageResult{reply: line, note: line}
	case channel == "" || chatID == "" || constants.IsInternalChannel(channel):
		line := "This chat can't receive files. " + saved
		return "saved, chat can't receive files", imageResult{reply: line, note: line}
	}
	maxSize := int64(t.al.GetConfig().Agents.Defaults.GetMaxMediaSize())
	if img.Size > maxSize {
		line := "Image too large to send. " + saved
		return "saved, too large to send", imageResult{reply: line, note: line}
	}

	f, err := os.Open(filepath.Join(t.agent.Workspace, filepath.FromSlash(path)))
	if err != nil {
		line := "Image not sent: it could not be read. " + saved
		return "saved, not sent: " + err.Error(), imageResult{reply: line, note: line}
	}
	defer utils.CloseQuietly(f)
	results, err := t.al.SendFiles(ctx, channel, chatID,
		[]tools.OutgoingFile{{File: f, Filename: filepath.Base(path), MaxSize: maxSize}})
	switch {
	case errors.Is(err, tools.ErrNoFileSupport):
		line := "This chat can't receive files. " + saved
		return "saved, chat can't receive files", imageResult{reply: line, note: line}
	case err == nil && len(results) == 1 && results[0] == nil:
		return "sent", imageResult{note: "[Image sent to the chat and saved as " + path + ".]"}
	case err == nil && len(results) == 1 && errors.Is(results[0], tools.ErrDeliveryUnconfirmed):
		return "sending, not confirmed", imageResult{note: "[Image sent to the chat (not confirmed yet) and saved as " + path + ".]"}
	case err == nil && len(results) == 1:
		err = results[0]
	case err == nil:
		err = errors.New("no delivery report")
	}
	line := fmt.Sprintf("Image not sent (%v). %s", err, saved)
	return "saved, not sent: " + err.Error(), imageResult{reply: line, note: line}
}

// imageCanReachChat reports whether the turn answers a chat an image could
// be sent to: not another agent, and not an internal channel.
func (t *turnImages) imageCanReachChat() bool {
	channel := t.opts.Channel
	return !constants.RepliesToAgent(channel) && channel != "" && t.opts.ChatID != "" &&
		!constants.IsInternalChannel(channel)
}

// workspaceOwner names the agent whose workspace the images are saved in:
// the agent's name, or for a clone its source's (whose workspace it uses).
func (t *turnImages) workspaceOwner() string {
	if t.agent.Spec.IsClone() && strings.TrimSpace(t.agent.Name) == "" {
		return t.agent.Spec.SourceID
	}
	return t.agent.DisplayName()
}

// maxImageURLChars caps an image URL shown in a reply or logged.
const maxImageURLChars = 500

// capImageURL is url cut to maxImageURLChars characters, then "…".
func capImageURL(url string) string {
	runes := []rune(url)
	if len(runes) <= maxImageURLChars {
		return url
	}
	return string(runes[:maxImageURLChars]) + "…"
}

// saveImage writes img's data in the agent's workspace, under a folder for
// the day, with the area's exact modes; it returns the workspace path.
func (t *turnImages) saveImage(img spawnllm.GeneratedImage) (string, error) {
	now := t.al.clk().Now()
	name := fmt.Sprintf("image-%s%03d-%s%s", now.Format("150405"), now.Nanosecond()/1e6,
		uuid.NewString()[:8], imageExtension(img))
	rel := generatedImagesDir + "/" + now.Format("2006-01-02") + "/" + name
	full := filepath.Join(t.agent.Workspace, filepath.FromSlash(rel))
	modes := agentModes(t.al.GetConfig(), full)
	if err := fileutil.MkdirAllExact(filepath.Dir(full), modes.Dir); err != nil {
		return "", err
	}
	if err := fileutil.WriteFileExact(full, img.Data, modes.File); err != nil {
		return "", err
	}
	return rel, nil
}

// imageExtension is the file extension for an image: from its content type,
// else from its bytes, else ".bin".
func imageExtension(img spawnllm.GeneratedImage) string {
	ct, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(img.ContentType)), ";")
	switch ct {
	case "image/png":
		return ".png"
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/svg+xml":
		return ".svg"
	}
	if kind, err := filetype.Match(img.Data); err == nil && kind != filetype.Unknown {
		return "." + kind.Extension
	}
	return ".bin"
}

// withImageNotes is content followed by lines, one per line, after a blank
// line.
func withImageNotes(content string, lines []string) string {
	if len(lines) == 0 {
		return content
	}
	joined := strings.Join(lines, "\n")
	if content == "" {
		return joined
	}
	return content + "\n\n" + joined
}
