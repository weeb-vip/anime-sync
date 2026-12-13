package eventing

import (
	"context"
	"encoding/base64"
	"testing"

	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/ThatCatDev/ep/v2/event"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/media_tag_processor"
	"github.com/weeb-vip/anime-sync/internal/services/tag_processor"
)

// transform runs body through the NATS transform middleware the way ep
// delivers it -- base64 under RawData["Data"] -- and returns what the
// processor would have been handed.
func transform[P any](t *testing.T, body string) (P, error) {
	t.Helper()
	ctx := logger.WithCtx(context.Background(), zap.NewNop())

	var seen P
	called := false
	next := func(_ context.Context, e event.Event[*epNats.Message, P]) (*event.Event[*epNats.Message, P], error) {
		called = true
		seen = e.Payload
		return &e, nil
	}

	_, err := NewNatsTransformMiddleware[P]().Process(ctx, event.Event[*epNats.Message, P]{
		RawData: map[string]interface{}{"Data": base64.StdEncoding.EncodeToString([]byte(body))},
	}, next)
	if err == nil {
		require.True(t, called, "the processor must be reached")
	}

	return seen, err
}

func TestNatsTransform_MediaTagEnvelope(t *testing.T) {
	// Shaped like Debezium's output for media_tag: text[] as a JSON array,
	// real as a number, uuid and timestamptz as strings.
	body := `{"schema":{"type":"struct"},"payload":{
		"before":null,
		"after":{"media_kind":"work","media_id":"7b0c5c8e-8a4d-4f7e-9d1a-2f1d1c3e4b5a","tag_id":42,
			"sources":["myanimelist","anilist"],"score":0.85,"is_spoiler":true,
			"updated_at":"2026-12-13T10:00:00.123456Z"},
		"source":{"table":"media_tag","ts_ms":1797177600000},"op":"c"}}`

	got, err := transform[media_tag_processor.Payload](t, body)

	require.NoError(t, err)
	require.NotNil(t, got.After)
	assert.Nil(t, got.Before)
	assert.Equal(t, "work", got.After.MediaKind)
	assert.Equal(t, int64(42), got.After.TagID)
	assert.Equal(t, []string{"myanimelist", "anilist"}, got.After.Sources)
	assert.Equal(t, float32(0.85), got.After.Score)
	assert.True(t, got.After.IsSpoiler)
}

func TestNatsTransform_TagDeleteCarriesOnlyTheKey(t *testing.T) {
	// Default replica identity: a delete's before image has the primary key
	// and nulls, even for NOT NULL columns.
	body := `{"schema":{},"payload":{"before":{"id":7,"slug":null,"name":null,"category":null,
		"description":null,"is_adult":null,"parent_id":null,"created_at":null,"updated_at":null},
		"after":null,"source":{"table":"tag"},"op":"d"}}`

	got, err := transform[tag_processor.Payload](t, body)

	require.NoError(t, err)
	require.NotNil(t, got.Before)
	assert.Nil(t, got.After)
	assert.Equal(t, int64(7), got.Before.ID)
}

func TestNatsTransform_TombstoneIsAnEmptyPayload(t *testing.T) {
	for name, body := range map[string]string{"empty": "", "null": "null", "whitespace": " \n"} {
		t.Run(name, func(t *testing.T) {
			got, err := transform[media_tag_processor.Payload](t, body)

			require.NoError(t, err, "a tombstone must not go to the retry subject")
			assert.Nil(t, got.Before)
			assert.Nil(t, got.After)
		})
	}
}

func TestNatsTransform_GarbageIsStillAnError(t *testing.T) {
	_, err := transform[media_tag_processor.Payload](t, "{not json")

	assert.Error(t, err)
}
