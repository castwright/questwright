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

// errNoChannel is the one failed lookup that trying again won't fix.
var errNoChannel = errors.New("that Google account has no YouTube channel")

// whoami asks the platform who signed in: the stable user ID its chat carries
// (Twitch, Kick and Discord user IDs; the YouTube channel ID) and a name to show.
func (s *Service) whoami(ctx context.Context, p Provider, tok *oauth2.Token) (id, display string, err error) {
	base := strings.TrimRight(p.Platform.APIURL, "/")
	switch p.Type {
	case "twitch":
		var out struct {
			Data []struct {
				ID          string `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"data"`
		}
		if err := s.getJSON(ctx, base+"/helix/users", tok, map[string]string{"Client-Id": p.ClientID}, &out); err != nil {
			return "", "", err
		}
		if len(out.Data) == 0 {
			return "", "", errors.New("no user in the response")
		}
		return out.Data[0].ID, out.Data[0].DisplayName, nil
	case "youtube":
		var out struct {
			Items []struct {
				ID      string `json:"id"`
				Snippet struct {
					Title string `json:"title"`
				} `json:"snippet"`
			} `json:"items"`
		}
		if err := s.getJSON(ctx, base+"/youtube/v3/channels?part=snippet&mine=true", tok, nil, &out); err != nil {
			return "", "", err
		}
		if len(out.Items) == 0 {
			return "", "", errNoChannel
		}
		return out.Items[0].ID, out.Items[0].Snippet.Title, nil
	case "kick":
		var out struct {
			Data []struct {
				UserID json.Number `json:"user_id"`
				Name   string      `json:"name"`
			} `json:"data"`
		}
		if err := s.getJSON(ctx, base+"/public/v1/users", tok, nil, &out); err != nil {
			return "", "", err
		}
		if len(out.Data) == 0 || out.Data[0].UserID == "" {
			return "", "", errors.New("no user in the response")
		}
		return out.Data[0].UserID.String(), out.Data[0].Name, nil
	case "discord":
		var out struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalName string `json:"global_name"`
		}
		if err := s.getJSON(ctx, base+"/api/users/@me", tok, nil, &out); err != nil {
			return "", "", err
		}
		if out.ID == "" {
			return "", "", errors.New("no user in the response")
		}
		name := out.GlobalName
		if name == "" {
			name = out.Username
		}
		return out.ID, name, nil
	}
	return "", "", fmt.Errorf("no sign-in support for %s", p.Type)
}

func (s *Service) getJSON(ctx context.Context, url string, tok *oauth2.Token, headers map[string]string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	tok.SetAuthHeader(req)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("the platform answered " + strconv.Itoa(resp.StatusCode))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}
