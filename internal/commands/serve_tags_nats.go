package commands

import (
	"log"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-sync/internal/eventing"
)

// The scraper's tag taxonomy: canonical tags, then the tags on each title.
// One command per subject, as every consumer here is, so each runs as its
// own deployment with its own durable consumer.

var serveTagNatsCmd = &cobra.Command{
	Use:   "serve-tag-nats",
	Short: "Consume tag taxonomy change events (anime-db.public.tag) from NATS JetStream",
	RunE: func(cmd *cobra.Command, args []string) error {
		log.Println("Running tag eventing over NATS...")

		return eventing.EventingTagNats()
	},
}

var serveMediaTagNatsCmd = &cobra.Command{
	Use:   "serve-media-tag-nats",
	Short: "Consume per-title tag change events (anime-db.public.media_tag) from NATS JetStream",
	RunE: func(cmd *cobra.Command, args []string) error {
		log.Println("Running media_tag eventing over NATS...")

		return eventing.EventingMediaTagNats()
	},
}

func init() {
	rootCmd.AddCommand(serveTagNatsCmd)
	rootCmd.AddCommand(serveMediaTagNatsCmd)
}
