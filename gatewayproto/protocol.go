/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package gatewayproto

import (
	"strconv"
	"strings"
)

// ClientInfo is the client block of ConnectParams.
type ClientInfo struct {
	ID              string `json:"id"`
	DisplayName     string `json:"displayName,omitempty"`
	Version         string `json:"version"`
	Platform        string `json:"platform"`
	DeviceFamily    string `json:"deviceFamily,omitempty"`
	ModelIdentifier string `json:"modelIdentifier,omitempty"`
	Mode            string `json:"mode"`
	InstanceID      string `json:"instanceId,omitempty"`
}

// DeviceIdentity is the device block of ConnectParams (Ed25519 identity + signed nonce).
type DeviceIdentity struct {
	ID        string `json:"id"`
	PublicKey string `json:"publicKey"`
	Signature string `json:"signature"`
	SignedAt  int64  `json:"signedAt"`
	Nonce     string `json:"nonce"`
}

// ConnectAuth carries the credential family presented at connect.
type ConnectAuth struct {
	Token          string `json:"token,omitempty"`
	BootstrapToken string `json:"bootstrapToken,omitempty"`
	DeviceToken    string `json:"deviceToken,omitempty"`
	Password       string `json:"password,omitempty"`
}

// ConnectParams is the params of the first "connect" request frame.
type ConnectParams struct {
	MinProtocol int             `json:"minProtocol"`
	MaxProtocol int             `json:"maxProtocol"`
	Client      ClientInfo      `json:"client"`
	Caps        []string        `json:"caps,omitempty"`
	Commands    []string        `json:"commands,omitempty"`
	Permissions map[string]bool `json:"permissions,omitempty"`
	Role        string          `json:"role,omitempty"`
	Scopes      []string        `json:"scopes,omitempty"`
	Device      *DeviceIdentity `json:"device,omitempty"`
	Auth        *ConnectAuth    `json:"auth,omitempty"`
	Locale      string          `json:"locale,omitempty"`
	UserAgent   string          `json:"userAgent,omitempty"`
}

// ChallengePayload is the payload of the connect.challenge event sent on open.
type ChallengePayload struct {
	Nonce string `json:"nonce"`
	Ts    int64  `json:"ts"`
}

// EventConnectChallenge is the event name of the pre-auth challenge.
const EventConnectChallenge = "connect.challenge"

// HelloOk is the payload of the successful connect response (inside a res frame).
type HelloOk struct {
	Type     string        `json:"type"` // always "hello-ok"
	Protocol int           `json:"protocol"`
	Server   HelloServer   `json:"server"`
	Features HelloFeatures `json:"features"`
	Auth     HelloAuth     `json:"auth"`
	Policy   HelloPolicy   `json:"policy"`
	// ReplyAudio answers a client that declared CapReplyAudio in its connect
	// caps; it is absent for every other client.
	ReplyAudio *HelloReplyAudio `json:"replyAudio,omitempty"`
}

// CapReplyAudio names the connect cap a client declares when it plays voice
// replies (audio events in the format HelloReplyAudio names): it is sent as
// "reply-audio=N", N the whole seconds of audio the client can buffer. The
// server sends at most that much ahead of playing time.
const CapReplyAudio = "reply-audio"

// MaxReplyAudioSeconds is the largest buffer a client's reply-audio cap is
// taken to declare; a larger N counts as this. It matches the default
// longest spoken reply (channels.device.reply_audio.max_seconds), and keeps
// a wild value from making the server send a whole reply at once.
const MaxReplyAudioSeconds = 120

// ReplyAudioSeconds returns the seconds of audio caps declares the client
// can buffer, from its first valid "reply-audio=N" entry, N a whole number
// of at least 1 (capped at MaxReplyAudioSeconds). ok is false when there is
// none: a bare "reply-audio", N of 0, negative or not a whole number
// declares nothing, and such a client gets no voice replies.
func ReplyAudioSeconds(caps []string) (seconds int, ok bool) {
	for _, c := range caps {
		v, found := strings.CutPrefix(c, CapReplyAudio+"=")
		if !found || v == "" || strings.Trim(v, "0123456789") != "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil { // only digits: the number is too large for an int
			return MaxReplyAudioSeconds, true
		}
		if n > 0 {
			return min(n, MaxReplyAudioSeconds), true
		}
	}
	return 0, false
}

// EventAudio is the event name of a voice-reply audio chunk.
const EventAudio = "audio"

// Voice-reply audio formats (HelloReplyAudio.Format, AudioPayload.Format).
const (
	// AudioFormatPCMS16LE is raw PCM: 16-bit signed little-endian samples.
	AudioFormatPCMS16LE = "pcm_s16le"
)

// HelloReplyAudio says whether this connection gets voice replies and in
// which format. Available false carries no format.
type HelloReplyAudio struct {
	Available  bool   `json:"available"`
	Format     string `json:"format,omitempty"`
	SampleRate int    `json:"sampleRate,omitempty"`
	Channels   int    `json:"channels,omitempty"`
}

// AudioPayload is the payload of an audio event: one chunk of a run's voice
// reply, or the event that ends it. Seq counts a run's audio events from 1,
// apart from its agent and chat events. Data is base64; it is empty on an
// event that ends the stream without audio (Error says why).
type AudioPayload struct {
	RunID      string `json:"runId"`
	Seq        uint64 `json:"seq"`
	Format     string `json:"format"`
	SampleRate int    `json:"sampleRate"`
	Data       string `json:"data"`
	Final      bool   `json:"final"`
	Error      string `json:"error,omitempty"`
}

type HelloServer struct {
	Version string `json:"version"`
	ConnID  string `json:"connId"`
}

type HelloFeatures struct {
	Methods []string `json:"methods"`
	Events  []string `json:"events"`
}

// HelloDeviceToken is one issued device token (one per granted role).
type HelloDeviceToken struct {
	DeviceToken string   `json:"deviceToken"`
	Role        string   `json:"role"`
	Scopes      []string `json:"scopes"`
	IssuedAtMs  int64    `json:"issuedAtMs"`
}

type HelloAuth struct {
	DeviceToken  string             `json:"deviceToken,omitempty"`
	Role         string             `json:"role"`
	Scopes       []string           `json:"scopes"`
	IssuedAtMs   int64              `json:"issuedAtMs,omitempty"`
	DeviceTokens []HelloDeviceToken `json:"deviceTokens,omitempty"`
}

type HelloPolicy struct {
	MaxPayload       int `json:"maxPayload"`
	MaxBufferedBytes int `json:"maxBufferedBytes"`
	TickIntervalMs   int `json:"tickIntervalMs"`
}

// Policy limits advertised in hello-ok (server-constants.ts).
const (
	MaxPayloadBytes        = 25 * 1024 * 1024
	MaxBufferedBytes       = 50 * 1024 * 1024
	MaxPreauthPayloadBytes = 64 * 1024
	TickIntervalMs         = 30_000
)

// MaxIdempotencyKeyBytes is the longest chat.send idempotencyKey accepted, in
// bytes. The key becomes the run id that every event of the reply carries
// and that is stored with the message, so a longer one is refused as
// INVALID_REQUEST before anything is queued. It is not advertised in hello-ok.
const MaxIdempotencyKeyBytes = 128

// Client modes (client-info.ts GATEWAY_CLIENT_MODES).
const (
	ModeNode    = "node"
	ModeUI      = "ui"
	ModeBackend = "backend"
)

// Roles (role-policy.ts).
const (
	RoleOperator = "operator"
	RoleNode     = "node"
)
