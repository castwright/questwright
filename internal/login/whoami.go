package login

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/oauth2"
)

// NoChannel is a lookup that worked, and found the account has no channel. Trying
// again won't fix that, so it's worded for whoever signed in.
type NoChannel string

func (e NoChannel) Error() string { return string(e) }

const errNoChannel = NoChannel("that Google account has no YouTube channel")

func (s *Service) whoami(ctx context.Context, p Provider, tok *oauth2.Token) (id, display string, err error) {
	who, err := p.WhoAmI(ctx, s.client, tok)
	return who.ID, who.Display, err
}

// Person is who a platform says a token belongs to.
type Person struct {
	ID      string // the stable user ID the platform's chat carries: on YouTube, the channel ID
	Display string // a name to show
	Channel string // what their channel is called in a config: a Twitch login, a Kick slug or a YouTube channel ID
}

// ChannelOwner is WhoAmI for someone granting access to their channel, so Channel
// is filled in. It's the platform's word for which channel that is, not theirs.
func (p Provider) ChannelOwner(ctx context.Context, client *http.Client, tok *oauth2.Token) (Person, error) {
	who, err := p.WhoAmI(ctx, client, tok)
	if err != nil {
		return Person{}, err
	}
	if p.Type == "kick" {
		var out struct {
			Data []struct {
				ID   json.Number `json:"broadcaster_user_id"`
				Slug string      `json:"slug"`
			} `json:"data"`
		}
		// With nothing asked for, it's the token's own channel.
		if err := getJSON(ctx, client, strings.TrimRight(p.Platform.APIURL, "/")+"/public/v1/channels", tok, nil, &out); err != nil {
			return Person{}, err
		}
		if len(out.Data) != 1 || out.Data[0].ID.String() != who.ID {
			return Person{}, NoChannel("that account has no channel of its own")
		}
		who.Channel = strings.ToLower(out.Data[0].Slug)
	}
	if who.ID == "" || who.Channel == "" {
		return Person{}, errors.New("no channel in the response")
	}
	return who, nil
}

// WhoAmI asks the platform who a token belongs to.
func (p Provider) WhoAmI(ctx context.Context, client *http.Client, tok *oauth2.Token) (Person, error) {
	base := strings.TrimRight(p.Platform.APIURL, "/")
	switch p.Type {
	case "twitch":
		var out struct {
			Data []struct {
				ID          string `json:"id"`
				Login       string `json:"login"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if err := getJSON(ctx, client, base+"/helix/users", tok, map[string]string{"Client-Id": p.ClientID}, &out); err != nil {
			return Person{}, err
		}
		if len(out.Data) == 0 {
			return Person{}, errors.New("no user in the response")
		}
		return Person{ID: out.Data[0].ID, Display: out.Data[0].DisplayName, Channel: strings.ToLower(out.Data[0].Login)}, nil
	case "youtube":
		var out struct {
			Items []struct {
				ID      string `json:"id"`
				Snippet struct {
					Title string `json:"title"`
				} `json:"snippet"`
			} `json:"items"`
		}
		if err := getJSON(ctx, client, base+"/youtube/v3/channels?part=snippet&mine=true", tok, nil, &out); err != nil {
			return Person{}, err
		}
		if len(out.Items) == 0 {
			return Person{}, errNoChannel
		}
		return Person{ID: out.Items[0].ID, Display: out.Items[0].Snippet.Title, Channel: out.Items[0].ID}, nil
	case "kick":
		var out struct {
			Data []struct {
				UserID json.Number `json:"user_id"`
				Name   string      `json:"name"`
			} `json:"data"`
		}
		if err := getJSON(ctx, client, base+"/public/v1/users", tok, nil, &out); err != nil {
			return Person{}, err
		}
		if len(out.Data) == 0 || out.Data[0].UserID == "" {
			return Person{}, errors.New("no user in the response")
		}
		return Person{ID: out.Data[0].UserID.String(), Display: out.Data[0].Name}, nil
	case "discord":
		var out struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
		}
		if err := getJSON(ctx, client, base+"/api/users/@me", tok, nil, &out); err != nil {
			return Person{}, err
		}
		if out.ID == "" {
			return Person{}, errors.New("no user in the response")
		}
		name := out.GlobalName
		if name == "" {
			name = out.Username
		}
		return Person{ID: out.ID, Display: name}, nil
	}
	return Person{}, fmt.Errorf("no sign-in support for %s", p.Type)
}

func getJSON(ctx context.Context, client *http.Client, url string, tok *oauth2.Token, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	tok.SetAuthHeader(req)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("the platform answered " + strconv.Itoa(resp.StatusCode))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}
