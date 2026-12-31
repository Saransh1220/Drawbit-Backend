package content

import (
	"time"

	"github.com/drawbit/backend/internal/modules/interview/domain"
)

// These optional coaching examples belong to the original published versions (and v2 errata patches).
// They supplement the requirement hints without changing the immutable manifests.
var requirementExamplesV1 = map[string]domain.RequirementExamples{
	"webhook-delivery": {
		Functional:    "A merchant can subscribe to order events and inspect previous delivery attempts.",
		NonFunctional: "Ticket purchases complete even when a merchant endpoint is unavailable.",
	},
	"chat-messaging": {
		Functional:    "A user can send messages to a group and see unread messages after reconnecting.",
		NonFunctional: "Devices should agree on message order within a conversation.",
	},
	"collab-whiteboard": {
		Functional:    "Invited teammates can edit the same board and resume work after going offline.",
		NonFunctional: "Boards converge after editors reconnect without losing accepted edits.",
	},
	"flash-sale-holds": {
		Functional:    "A shopper can hold an item temporarily and confirm the purchase before the hold expires.",
		NonFunctional: "Two concurrent shoppers must never receive the last available item.",
	},
	"job-scheduler": {
		Functional:    "A customer can schedule a recurring report and inspect the status of each run.",
		NonFunctional: "A retry after worker failure must not publish the same report twice.",
	},
	"key-value-store": {
		Functional:    "Clients can store, retrieve, and delete values by key.",
		NonFunctional: "State how fresh a read must be after a successful write and what availability you need during failures.",
	},
	"media-thumbnails": {
		Functional:    "Sellers can upload an image and buyers can view thumbnail versions in listings.",
		NonFunctional: "Pick a time target for most thumbnails to become available after the upload completes.",
	},
	"metrics-alerting": {
		Functional:    "Teams can send metrics, view recent values, and set threshold alerts.",
		NonFunctional: "Set a target for alert delay, including how late data affects that target.",
	},
	"notification-service": {
		Functional:    "A patient can choose a reminder channel and stop a reminder by canceling the appointment.",
		NonFunctional: "Most reminders should arrive within a defined window even during peak appointment hours.",
	},
	"rate-limiter": {
		Functional:    "The service can accept or reject incoming requests according to a tenant's configured limits.",
		NonFunctional: "Set a latency budget for the limit decision and a tolerance for overshoot under bursts.",
	},
	"ridesharing-dispatch": {
		Functional:    "Riders can request a trip and receive a match with an available nearby driver.",
		NonFunctional: "Avoid double-assigning a driver and set a target for how quickly a rider gets a match.",
	},
	"social-feed": {
		Functional:    "A user can publish a post and browse posts from accounts they follow.",
		NonFunctional: "Choose how quickly new posts should appear in followers' feeds during a traffic spike.",
	},
	"url-shortener": {
		Functional:    "A user can create a short link, and visitors can use it to reach the original URL.",
		NonFunctional: "Define a redirect latency target and a time limit for a revoked link to stop redirecting.",
	},
	"video-streaming": {
		Functional:    "Creators can upload videos and viewers can play them at different quality levels.",
		NonFunctional: "Set a startup-delay target and explain how playback should behave on a slow connection.",
	},
	"web-crawler": {
		Functional:    "Given a list of URLs, the system can fetch pages and discover links for future crawls.",
		NonFunctional: "Limit request frequency per site while meeting your overall crawl freshness target.",
	},
}

// PopulateAttemptViews adds catalog-owned coaching only after a Requirements hint is unlocked.
func PopulateAttemptViews(attempt *domain.Attempt, q domain.QuestionManifest, now time.Time) {
	domain.PopulateAttemptViews(attempt, q, now)
	attempt.RequirementExamples = nil
	if attempt.Mode == domain.ModeGuided && (q.Version == 1 || q.Version == 2) && len(attempt.ShownHints[domain.StageBriefClarify]) > 0 {
		if examples, ok := requirementExamplesV1[q.Slug]; ok {
			attempt.RequirementExamples = &examples
		}
	}
}
