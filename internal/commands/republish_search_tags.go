package commands

import (
	"fmt"
	"log"

	"github.com/spf13/cobra"
	"github.com/weeb-vip/anime-sync/internal/eventing"
	"github.com/weeb-vip/anime-sync/internal/services/search_tag_service"
)

var (
	republishKinds    []string
	republishPageSize int
)

// One-off, run once after TAGS_SOURCE becomes media_tag. Safe to repeat: each
// record states a title's tags as they stand.
var republishSearchTagsCmd = &cobra.Command{
	Use:   "republish-search-tags",
	Short: "Publish every title's normalised tags to the search subjects (re-push after TAGS_SOURCE=media_tag)",
	RunE: func(cmd *cobra.Command, args []string) error {
		kinds := make([]search_tag_service.Kind, 0, len(republishKinds))
		for _, k := range republishKinds {
			switch kind := search_tag_service.Kind(k); kind {
			case search_tag_service.KindAnime, search_tag_service.KindWork:
				kinds = append(kinds, kind)
			default:
				return fmt.Errorf("--kind must be %q or %q, got %q", search_tag_service.KindAnime, search_tag_service.KindWork, k)
			}
		}
		if republishPageSize <= 0 {
			return fmt.Errorf("--page-size must be positive, got %d", republishPageSize)
		}

		log.Println("Republishing search tags...")

		return eventing.RepublishSearchTags(kinds, republishPageSize)
	},
}

func init() {
	republishSearchTagsCmd.Flags().StringSliceVar(&republishKinds, "kind", []string{"anime", "work"},
		"which titles to republish: anime, work, or both")
	republishSearchTagsCmd.Flags().IntVar(&republishPageSize, "page-size", 500,
		"titles read per query")
	rootCmd.AddCommand(republishSearchTagsCmd)
}
