package eventing

import (
	"context"

	"github.com/ThatCatDev/ep/v2/drivers"
	epNats "github.com/ThatCatDev/ep/v2/drivers/nats"
	"github.com/ThatCatDev/ep/v2/event"
	"github.com/ThatCatDev/ep/v2/middlewares/nats/backoffretry"
	"github.com/ThatCatDev/ep/v2/processor"
	"github.com/weeb-vip/anime-sync/config"
	"github.com/weeb-vip/anime-sync/internal/db"
	"github.com/weeb-vip/anime-sync/internal/logger"
	"github.com/weeb-vip/anime-sync/internal/services/media_tag_processor"
	"github.com/weeb-vip/anime-sync/internal/services/tag_processor"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

// EventingTagNats copies the scraper's tag taxonomy (anime-db.public.tag) into
// tags.
func EventingTagNats() error {
	return runCDCConsumer(func(database *db.DB) func(context.Context, event.Event[*epNats.Message, tag_processor.Payload]) (event.Event[*epNats.Message, tag_processor.Payload], error) {
		return tag_processor.NewTagProcessor[*epNats.Message](database).Process
	})
}

// EventingMediaTagNats copies the scraper's per-title tags
// (anime-db.public.media_tag) into anime_tags and work_tags.
//
// It runs whatever TAGS_SOURCE says. TAGS_SOURCE only decides whether the
// anime consumer keeps deriving anime tags from genres alongside it; the
// links this writes carry their sources, and the genres path leaves those
// alone.
func EventingMediaTagNats() error {
	return runCDCConsumer(func(database *db.DB) func(context.Context, event.Event[*epNats.Message, media_tag_processor.Payload]) (event.Event[*epNats.Message, media_tag_processor.Payload], error) {
		return media_tag_processor.NewMediaTagProcessor[*epNats.Message](database).Process
	})
}

// runCDCConsumer is the shape of a consumer that only writes to the database:
// the CDC subject, its retry subject in the same process, and the dead-letter
// subject after that. The same wiring as EventingWorkNats, which also
// publishes and so cannot share it; see there and newNatsRetryDriver for why
// each driver is configured as it is.
func runCDCConsumer[P any](build func(database *db.DB) func(context.Context, event.Event[*epNats.Message, P]) (event.Event[*epNats.Message, P], error)) error {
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

	process := build(db.NewDB(cfg.DBConfig))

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
