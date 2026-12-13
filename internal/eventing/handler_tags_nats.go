package eventing

import (
	"context"
	"time"

	"github.com/ThatCatDev/ep/v2/drivers"
	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/ThatCatDev/ep/v2/event"
	"github.com/ThatCatDev/ep/v2/middlewares/nats/backoffretry"
	"github.com/ThatCatDev/ep/v2/processor"
	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/db/repositories/search_tags"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/media_tag_processor"
	"github.com/weeb-vip/anime-sync/internal/services/search_tag_service"
	"github.com/weeb-vip/anime-sync/internal/services/tag_processor"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// EventingTagNats copies the scraper's tag taxonomy (anime-db.public.tag) into
// tags.
//
// A longer ack wait than the default 30s: with TAGS_SOURCE=media_tag a rename
// re-sends the search tags of every title carrying the tag, one publish each,
// and a broad genre can be on thousands of titles. Redelivering the event
// half-way through would only start that again.
func EventingTagNats() error {
	return runCDCConsumer(tagAckWait, func(database *db.DB, searchTags search_tag_service.SearchTagService) func(context.Context, event.Event[*epNats.Message, tag_processor.Payload]) (event.Event[*epNats.Message, tag_processor.Payload], error) {
		return tag_processor.NewTagProcessor[*epNats.Message](database, searchTags).Process
	})
}

const tagAckWait = 5 * time.Minute

// EventingMediaTagNats copies the scraper's per-title tags
// (anime-db.public.media_tag) into anime_tags and work_tags.
//
// It runs whatever TAGS_SOURCE says. TAGS_SOURCE only decides whether the
// anime consumer keeps deriving anime tags from genres alongside it -- and,
// with media_tag, whether each change is also sent on to search; the links
// this writes carry their sources, and the genres path leaves those alone.
func EventingMediaTagNats() error {
	return runCDCConsumer(0, func(database *db.DB, searchTags search_tag_service.SearchTagService) func(context.Context, event.Event[*epNats.Message, media_tag_processor.Payload]) (event.Event[*epNats.Message, media_tag_processor.Payload], error) {
		return media_tag_processor.NewMediaTagProcessor[*epNats.Message](database, searchTags).Process
	})
}

// runCDCConsumer is the shape of a consumer that writes to the database and,
// at most, tells search about it: the CDC subject, its retry subject in the
// same process, and the dead-letter subject after that. The same wiring as
// EventingWorkNats, which also publishes title records and so cannot share
// it; see there and newNatsRetryDriver for why each driver is configured as
// it is.
//
// build gets a SearchTagService only with TAGS_SOURCE=media_tag, and nil
// otherwise. ackWait zero keeps the driver's default.
func runCDCConsumer[P any](ackWait time.Duration, build func(database *db.DB, searchTags search_tag_service.SearchTagService) func(context.Context, event.Event[*epNats.Message, P]) (event.Event[*epNats.Message, P], error)) error {
	cfg := config.LoadConfigOrPanic()
	ctx := context.Background()
	log := logger.Get()
	ctx = logger.WithCtx(ctx, log)

	driver := epNats.NewNatsDriver(&epNats.Config{
		URL:               cfg.NatsConfig.URL,
		ConsumerGroupName: cfg.NatsConfig.ConsumerGroupName,
		// Bound to Debezium's stream: JetStream refuses a second stream over
		// a subject anime-db.> already covers.
		StreamName:              cfg.NatsConfig.StreamName,
		ConsumerAutoOffsetReset: &cfg.NatsConfig.Offset,
		AckWait:                 ackWait,
	})
	defer func(d drivers.Driver[*epNats.Message]) {
		if err := d.Close(); err != nil {
			log.Error("Error closing NATS driver", zap.String("error", err.Error()))
		}
	}(driver)

	retryDriver := newNatsRetryDriver(cfg)
	defer func(d drivers.Driver[*epNats.Message]) {
		if err := d.Close(); err != nil {
			log.Error("Error closing NATS retry driver", zap.String("error", err.Error()))
		}
	}(retryDriver)

	if err := cfg.TagsConfig.Validate(); err != nil {
		return err
	}
	database := db.NewDB(cfg.DBConfig)

	var searchTags search_tag_service.SearchTagService
	if cfg.TagsConfig.Source == config.TagsSourceMediaTag {
		// Its own driver with no StreamName, like every other publisher here:
		// the consumer driver names Debezium's stream, and publishing through
		// it would try to file algolia-sync inside ANIMEDB. See
		// newNatsProducerDriver.
		producerDriver := newNatsProducerDriver(cfg)
		defer func(d drivers.Driver[*epNats.Message]) {
			if err := d.Close(); err != nil {
				log.Error("Error closing NATS producer driver", zap.String("error", err.Error()))
			}
		}(producerDriver)

		searchTags = newSearchTagService(ctx, cfg, database, producerDriver)
	}
	log.Info("Search tags", zap.String("tags_source", cfg.TagsConfig.Source), zap.Bool("publishing", searchTags != nil))

	process := build(database, searchTags)

	retrySubject := cfg.NatsConfig.Subject + "-retry"
	dlqSubject := cfg.NatsConfig.Subject + "-dlq"

	processorInstance := processor.NewProcessor[*epNats.Message, P](driver, cfg.NatsConfig.Subject, process).
		AddMiddleware(NewNatsLoggerMiddleware[P]().Process).
		AddMiddleware(NewNatsTransformMiddleware[P]().Process).
		AddMiddleware(backoffretry.NewBackoffRetry[P](retryDriver, backoffretry.Config{
			MaxRetries: maxRetries,
			HeaderKey:  retryHeaderKey,
			RetryQueue: retrySubject,
		}).Process)

	retryProcessorInstance := processor.NewProcessor[*epNats.Message, P](retryDriver, retrySubject, process).
		AddMiddleware(NewNatsLoggerMiddleware[P]().Process).
		AddMiddleware(NewNatsTransformMiddleware[P]().Process).
		AddMiddleware(backoffretry.NewBackoffRetry[P](retryDriver, backoffretry.Config{
			MaxRetries: maxRetries,
			HeaderKey:  retryHeaderKey,
			RetryQueue: dlqSubject,
		}).Process)

	log.Info("Starting NATS processors",
		zap.String("subject", cfg.NatsConfig.Subject),
		zap.String("retry_subject", retrySubject),
		zap.String("dlq_subject", dlqSubject))

	group, groupCtx := errgroup.WithContext(ctx)
	group.Go(func() error { return processorInstance.Run(groupCtx) })
	group.Go(func() error { return retryProcessorInstance.Run(groupCtx) })

	if err := group.Wait(); err != nil && ctx.Err() == nil {
		log.Error("Error consuming messages", zap.String("error", err.Error()))

		return err
	}

	return nil
}

// newSearchTagService publishes each title's search tags onto the subject its
// full documents use -- AlgoliaSubject for anime, AlgoliaWorkSubject for works
// -- so algolia-sync applies the two in the order they were sent.
func newSearchTagService(ctx context.Context, cfg config.Config, database *db.DB, producerDriver drivers.Driver[*epNats.Message]) search_tag_service.SearchTagService {
	return search_tag_service.NewSearchTagService(
		search_tags.NewSearchTagRepository(database),
		natsProducer(ctx, producerDriver, cfg.NatsConfig.AlgoliaSubject),
		natsProducer(ctx, producerDriver, cfg.NatsConfig.AlgoliaWorkSubject),
	)
}
