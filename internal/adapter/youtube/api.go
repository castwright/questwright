package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"golang.org/x/oauth2"
)

// api is the YouTube Data API as one grant's owner.
type api struct {
	http   *http.Client
	base   string
	tokens oauth2.TokenSource
	quota  *quota
}

// errChatEnded means the broadcast's chat is over (or gone).
var errChatEnded = errors.New("live chat ended")

var errNoChannel = errors.New("the account has no YouTube channel")

type apiError struct {
	Status  int
	Reason  string
	Message string
}

func (e *apiError) Error() string {
	return fmt.Sprintf("youtube %d %s: %s", e.Status, e.Reason, e.Message)
}

// do makes one call, which costs that many units of the day's quota.
func (a *api) do(ctx context.Context, cost int64, method, path string, q url.Values, body, out any) error {
	tok, err := a.tokens.Token()
	if err != nil {
		return err
	}
	if err := a.quota.spend(ctx, cost); err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, a.base+path+"?"+q.Encode(), rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error struct {
				Message string `json:"message"`
				Errors  []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&e)
		ae := &apiError{Status: resp.StatusCode, Message: e.Error.Message}
		if len(e.Error.Errors) > 0 {
			ae.Reason = e.Error.Errors[0].Reason
		}
		a.quota.refused(ae)
		return ae
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// myChannel is the grant owner's channel ID.
func (a *api) myChannel(ctx context.Context) (string, error) {
	var resp struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := a.do(ctx, costLookup, http.MethodGet, "/channels", url.Values{"part": {"id"}, "mine": {"true"}}, nil, &resp); err != nil {
		return "", err
	}
	if len(resp.Items) == 0 {
		return "", errNoChannel
	}
	return resp.Items[0].ID, nil
}

// activeChat is the live chat ID of the grant owner's live broadcast, or ""
// when they aren't live.
func (a *api) activeChat(ctx context.Context) (string, error) {
	var resp struct {
		Items []struct {
			Snippet struct {
				LiveChatID string `json:"liveChatId"`
			} `json:"snippet"`
		} `json:"items"`
	}
	q := url.Values{"part": {"snippet"}, "broadcastStatus": {"active"}, "broadcastType": {"all"}}
	if err := a.do(ctx, costLookup, http.MethodGet, "/liveBroadcasts", q, nil, &resp); err != nil {
		return "", err
	}
	for _, it := range resp.Items {
		if it.Snippet.LiveChatID != "" {
			return it.Snippet.LiveChatID, nil
		}
	}
	return "", nil
}

// payment is what a Super Chat or Super Sticker cost.
type payment struct {
	AmountMicros int64  `json:"amountMicros,string"`
	Currency     string `json:"currency"` // ISO 4217
	Tier         int    `json:"tier"`     // YouTube's own size for it, 1 is the smallest
}

// tierCents is the least each tier costs in US cents, from tier 1 up. Past
// $100 a godsend is already at its cap, so the higher tiers don't matter.
var tierCents = []int64{100, 200, 500, 1000, 2000, 5000, 10000}

// cents is the payment in US cents: exact in dollars, else from the tier,
// which YouTube sets with the currency in mind. We have no exchange rates, so
// without a tier it counts as the smallest.
func (p payment) cents() int64 {
	if p.AmountMicros <= 0 {
		return 0
	}
	if p.Currency == "USD" {
		return p.AmountMicros / microsPerCent
	}
	return tierCents[min(max(p.Tier, 1), len(tierCents))-1]
}

// message is one live chat item.
type message struct {
	Snippet struct {
		Type                     string  `json:"type"`
		DisplayMessage           string  `json:"displayMessage"`
		SuperChatDetails         payment `json:"superChatDetails"`
		SuperStickerDetails      payment `json:"superStickerDetails"`
		MembershipGiftingDetails struct {
			GiftMembershipsCount int64 `json:"giftMembershipsCount"`
		} `json:"membershipGiftingDetails"`
	} `json:"snippet"`
	AuthorDetails struct {
		ChannelID   string `json:"channelId"`
		DisplayName string `json:"displayName"`
	} `json:"authorDetails"`
}

type messagePage struct {
	Items                 []message `json:"items"`
	NextPageToken         string    `json:"nextPageToken"`
	PollingIntervalMillis int64     `json:"pollingIntervalMillis"`
	OfflineAt             string    `json:"offlineAt"`
}

// messages reads one page of a live chat.
func (a *api) messages(ctx context.Context, chatID, page string) (messagePage, error) {
	var resp messagePage
	q := url.Values{"liveChatId": {chatID}, "part": {"snippet,authorDetails"}, "maxResults": {"2000"}}
	if page != "" {
		q.Set("pageToken", page)
	}
	err := a.do(ctx, costRead, http.MethodGet, "/liveChat/messages", q, nil, &resp)
	var ae *apiError
	if errors.As(err, &ae) && (ae.Reason == "liveChatEnded" || ae.Reason == "liveChatNotFound" || ae.Reason == "liveChatDisabled") {
		return resp, errChatEnded
	}
	return resp, err
}

// insert posts a line to a live chat.
func (a *api) insert(ctx context.Context, chatID, text string) error {
	body := map[string]any{"snippet": map[string]any{
		"liveChatId":         chatID,
		"type":               "textMessageEvent",
		"textMessageDetails": map[string]string{"messageText": text},
	}}
	return a.do(ctx, costReply, http.MethodPost, "/liveChat/messages", url.Values{"part": {"snippet"}}, body, nil)
}

// superChat is a Super Chat or Super Sticker from the channel's own list of them,
// which we can have without reading the chat.
type superChat struct {
	ID      string `json:"id"`
	Snippet struct {
		CreatedAt        time.Time `json:"createdAt"`
		AmountMicros     int64     `json:"amountMicros,string"`
		Currency         string    `json:"currency"`
		MessageType      int       `json:"messageType"` // the tier
		SupporterDetails struct {
			ChannelID   string `json:"channelId"`
			DisplayName string `json:"displayName"`
		} `json:"supporterDetails"`
	} `json:"snippet"`
}

func (s superChat) cents() int64 {
	return payment{AmountMicros: s.Snippet.AmountMicros, Currency: s.Snippet.Currency, Tier: s.Snippet.MessageType}.cents()
}

// superChats is the channel's latest 50, newest first. They can be up to 30 days old.
func (a *api) superChats(ctx context.Context) ([]superChat, error) {
	var resp struct {
		Items []superChat `json:"items"`
	}
	err := a.do(ctx, costLookup, http.MethodGet, "/superChatEvents", url.Values{"part": {"snippet"}, "maxResults": {"50"}}, nil, &resp)
	return resp.Items, err
}
