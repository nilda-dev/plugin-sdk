package nilda

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// WHICH OF THE SITE'S MEDIA YOUR PLUGIN SHOWS (`media.usage`, admitted by `media.read`).
//
// Core keeps a where-used index of the site's media: which page, post, setting or template shows which picture. It
// reads Core's own records, and it cannot read yours. A shop keeps its product photos as Core media ids in its own
// tables, so to Core's index a photo a live product shows looked unused: the media library's delete, "make private",
// focus point and alt text — and the assistant's media_delete, media_set_private, media_set_focus and media_alt_set —
// treated it as a picture nothing shows. Deleting it broke the product page; making it private blanked it.
//
// So Core asks you. Subscribe MediaUsageHook and hold `media.read`; before it changes a picture, Core sends the ids
// it is about to touch (at most MaxMediaUsageIDs a call) and you answer which of them your own records use:
//
//	return nilda.InitResult{Hooks: []string{nilda.MediaUsageHook}}, nil
//
//	func (p *Plugin) HandleHook(ctx context.Context, hook string, payload []byte) ([]byte, error) {
//		if out, handled, err := nilda.DispatchMediaUsage(ctx, hook, payload, p.mediaUsage); handled {
//			return out, err
//		}
//		// … your own hooks
//	}
//
// What Core does with the answer:
//
//   - Any use — live or not — makes the picture in use. Core refuses to delete it or make it private, as it refuses
//     for a picture one of its own pages shows, and names the use ("Shop · product · Vase"). A draft product is still
//     a use: deleting its photo would break it the day it goes on sale.
//   - A LIVE use (MediaUse.Live: visitors see it now — a product on sale) also makes Core ask the owner before a
//     re-crop (a new focus point) or a new alt text changes what that live place shows. A use that is not live is not
//     asked about for those.
//   - A plugin that is subscribed and does not answer — an error, a timeout, a crash — makes Core fail CLOSED: it
//     refuses the change and names your plugin, because "I could not ask" is not "nothing uses it". Answer from your
//     own tables, quickly; a picture you do not use, leave out — an empty `uses` is the answer "none of these".
//
// You can only answer for the ids you were asked: DispatchMediaUsage drops any use naming another id, so a plugin
// cannot claim (and so hold back) somebody else's media. It also cuts each Name to MaxMediaUseNameBytes.

// MediaUsageHook is the hook Core calls to ask which of some media ids your plugin uses. Admitted by the `media.read`
// grant, never by `hooks`; Core asks only a plugin that subscribed it at Init and holds `media.read`.
const MediaUsageHook = "media.usage"

// MaxMediaUsageIDs is the most media ids Core sends in one media.usage call; DispatchMediaUsage refuses a request with
// more.
const MaxMediaUsageIDs = 100

// MaxMediaUseNameBytes is the longest MediaUse.Name Core reads, in bytes; DispatchMediaUsage cuts a longer name at a
// character boundary.
const MaxMediaUseNameBytes = 200

// MediaUsageRequest is what media.usage receives: the Core media ids (UUIDs) Core is about to change.
type MediaUsageRequest struct {
	MediaIDs []string `json:"media_ids"`
}

// MediaUse is one of your records that shows one of the asked media.
type MediaUse struct {
	// MediaID is the asked id this record uses. A use naming an id that was not asked is dropped.
	MediaID string `json:"media_id"`
	// Kind is your short name for the sort of record ("product", "variant"); Core shows it beside your plugin's name.
	Kind string `json:"kind"`
	// ID is the record's own id in your tables.
	ID string `json:"id"`
	// Name is what a person reads: which record ("Vase"), not what sort — the kind says that. At most
	// MaxMediaUseNameBytes bytes.
	Name string `json:"name"`
	// Live is true when visitors see this use now (a product on sale). A use that is not live (a draft) is still a use:
	// Core refuses to delete or make private what it shows, but asks the owner only before changing what LIVE uses show.
	Live bool `json:"live"`
}

// MediaUsageResult is the answer to media.usage: every use, among the asked ids, your records make. None is an empty
// list.
type MediaUsageResult struct {
	Uses []MediaUse `json:"uses"`
}

// DispatchMediaUsage answers Core's media.usage hook with fn, and shapes the reply Core expects. handled is false for
// any other hook, so a plugin with hooks of its own passes it on.
//
// It refuses a request of more than MaxMediaUsageIDs ids, drops from fn's answer any use whose media id was not asked,
// and cuts each name to MaxMediaUseNameBytes. An error fn returns is the plugin not answering: Core then refuses the
// change it was about to make and names the plugin (fail closed), so return one only when you truly cannot tell.
func DispatchMediaUsage(ctx context.Context, hook string, payload []byte,
	fn func(context.Context, MediaUsageRequest) (MediaUsageResult, error)) (out []byte, handled bool, err error) {
	if hook != MediaUsageHook {
		return nil, false, nil
	}
	if fn == nil {
		return nil, true, fmt.Errorf("nilda: Core called %s and this plugin registered no handler for it", hook)
	}
	var req MediaUsageRequest
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, true, fmt.Errorf("nilda: %s payload: %w", hook, err)
	}
	if len(req.MediaIDs) > MaxMediaUsageIDs {
		return nil, true, fmt.Errorf("nilda: %s asks about at most %d media ids a call, got %d", hook, MaxMediaUsageIDs, len(req.MediaIDs))
	}
	res, err := fn(ctx, req)
	if err != nil {
		return nil, true, err
	}
	asked := make(map[string]bool, len(req.MediaIDs))
	for _, id := range req.MediaIDs {
		asked[id] = true
	}
	kept := MediaUsageResult{Uses: make([]MediaUse, 0, len(res.Uses))}
	for _, u := range res.Uses {
		if !asked[u.MediaID] {
			continue
		}
		u.Name = cutMediaUseName(u.Name)
		kept.Uses = append(kept.Uses, u)
	}
	out, err = json.Marshal(kept)
	if err != nil {
		return nil, true, fmt.Errorf("nilda: %s answer: %w", hook, err)
	}
	return out, true, nil
}

// cutMediaUseName makes name valid UTF-8 and at most MaxMediaUseNameBytes bytes, never splitting a character.
func cutMediaUseName(name string) string {
	name = strings.ToValidUTF8(name, "�")
	if len(name) <= MaxMediaUseNameBytes {
		return name
	}
	n := MaxMediaUseNameBytes
	for n > 0 && !utf8.RuneStart(name[n]) {
		n--
	}
	return name[:n]
}
