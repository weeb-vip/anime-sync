package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestTagsConfig_Validate(t *testing.T) {
	assert.NoError(t, TagsConfig{Source: TagsSourceGenres}.Validate())
	assert.NoError(t, TagsConfig{Source: TagsSourceMediaTag}.Validate())

	for _, bad := range []string{"", "media-tag", "Genres", "mediatag"} {
		assert.Error(t, TagsConfig{Source: bad}.Validate(), bad)
	}
}

func TestTagsConfig_DefaultsToGenres(t *testing.T) {
	t.Setenv("TAGS_SOURCE", "")
	cfg := LoadConfigOrPanic()

	assert.Equal(t, TagsSourceGenres, cfg.TagsConfig.Source)
}

func TestTagsConfig_FromEnvironment(t *testing.T) {
	t.Setenv("TAGS_SOURCE", "media_tag")
	cfg := LoadConfigOrPanic()

	assert.Equal(t, TagsSourceMediaTag, cfg.TagsConfig.Source)
}
