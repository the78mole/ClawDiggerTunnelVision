package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/the78mole/ClawDiggerTunnelVision/internal/rights"
	"github.com/the78mole/ClawDiggerTunnelVision/internal/view"
)

func jsonNumber(text string) json.Number {
	if _, err := strconv.ParseFloat(text, 64); err != nil || strings.ContainsAny(text, "xXpPiInN_") {
		return ""
	}
	return json.Number(text)
}

// wish for a token, as the coordinator takes it.
type wish struct {
	Person       person      `json:"person"`
	Name         string      `json:"name"`
	API          string      `json:"api"`
	MCP          string      `json:"mcp"`
	Security     bool        `json:"security"`
	Everywhere   bool        `json:"everywhere"`
	Repositories []string    `json:"repositories"`
	Budget       json.Number `json:"budget"`
	Days         int         `json:"days"`
}

var budgetPattern = regexp.MustCompile(`^[0-9]{1,5}(\.[0-9]{1,2})?$`)

// wishOf a form. false: something is missing or unknown. The coordinator checks it again.
func wishOf(given url.Values, who rights.Creator, isNew bool) (wish, bool) {
	one := wish{Person: person(who), Name: strings.TrimSpace(given.Get("name")), API: given.Get("api"), MCP: given.Get("mcp"), Security: given.Has("security"),
		Everywhere: given.Has("all"), Budget: json.Number(given.Get("budget"))}
	if !one.Everywhere {
		one.Repositories = slices.Compact(slices.Sorted(slices.Values(given["repository"])))
	}
	budget, err := strconv.ParseFloat(given.Get("budget"), 64)
	days, failed := strconv.Atoi(given.Get("days"))
	if isNew {
		one.Days = days
	}
	return one, rights.IsName(one.Name) && slices.Contains(rights.Levels, one.API) && slices.Contains(rights.Levels, one.MCP) && (one.API != rights.NoAccess || one.MCP != rights.NoAccess) &&
		err == nil && budgetPattern.MatchString(given.Get("budget")) && budget <= rights.MaxBudget && (one.Everywhere || len(one.Repositories) > 0) &&
		(!isNew || failed == nil && days >= 1 && days <= rights.MaxDays)
}

func (s *site) tokensOf(r *http.Request, who rights.Creator) (*view.Tokens, error) {
	found := &view.Tokens{}
	if who.Name == "" { // without a sign-in, there are none
		menu, err := read[view.Menu](r.Context(), s.desk, "/v1/pages/menu")
		if err != nil {
			return nil, err
		}
		found.Menu = *menu
		return found, nil
	}
	return found, s.desk.ask(r.Context(), http.MethodPost, "/v1/tokens/list", map[string]person{"person": person(who)}, found)
}

// showTokens of a person. With an error the page does not update itself, because the message would vanish then.
func (s *site) showTokens(w http.ResponseWriter, r *http.Request, who rights.Creator, failed bool) error {
	found, err := s.tokensOf(r, who)
	if err != nil {
		return err
	}
	f, status := s.frameFor(r, who), http.StatusOK
	if failed {
		status = http.StatusBadRequest
	}
	f.Tab, f.Menu, f.Title, f.Live = "/tokens", found.Menu, f.Plain("Access tokens"), !failed
	s.show(w, r, status, f, "tokens", tokens(found, nil, failed))
	return nil
}

// @relation(REV-095, REV-098, scope=function)
func (s *site) tokens(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	return s.showTokens(w, r, who, false)
}

func (s *site) showToken(w http.ResponseWriter, r *http.Request, who rights.Creator, failed bool) error {
	found, err := s.tokensOf(r, who)
	if err != nil {
		return err
	}
	place := slices.IndexFunc(found.Tokens, func(one view.Token) bool { return one.ID == r.PathValue("id") })
	if place < 0 {
		return errMissing
	}
	f, status := s.frameFor(r, who), http.StatusOK
	if failed {
		status = http.StatusBadRequest
	}
	f.Tab, f.Menu, f.Title, f.Live = "/tokens", found.Menu, found.Tokens[place].Name, !failed
	s.show(w, r, status, f, "token", tokens(found, &found.Tokens[place], failed))
	return nil
}

// token shows what one may do, to change it.
//
// @relation(REV-098, scope=function)
func (s *site) token(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	return s.showToken(w, r, who, false)
}

// createToken and show it on the only page that ever does. That does not update itself, because the token would vanish then.
//
// @relation(REV-095, REV-102, scope=function)
func (s *site) createToken(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	given := fields(r)
	if who.Name == "" || given.Get("action") != "create" {
		return unknown(w)
	}
	wanted, ok := wishOf(given, who, true)
	if !ok {
		return s.showTokens(w, r, who, true)
	}
	var created struct{ ID, Secret string }
	var refused *refusal
	if err := s.desk.ask(r.Context(), http.MethodPost, "/v1/tokens", wanted, &created); errors.As(err, &refused) && refused.status == http.StatusBadRequest {
		return s.showTokens(w, r, who, true)
	} else if err != nil {
		return err
	}
	found, err := s.tokensOf(r, who)
	if err != nil {
		return err
	}
	place := slices.IndexFunc(found.Tokens, func(one view.Token) bool { return one.ID == created.ID })
	if place < 0 {
		return errMissing
	}
	content := tokens(found, &found.Tokens[place], false)
	content.Secret = created.Secret
	f := s.frameFor(r, who)
	f.Tab, f.Menu, f.Title, f.Live = "/tokens", found.Menu, f.Plain("New access token"), false
	s.show(w, r, http.StatusOK, f, "created-token", content)
	return nil
}

// @relation(REV-098, scope=function)
func (s *site) changeToken(w http.ResponseWriter, r *http.Request, who rights.Creator) error {
	given, address := fields(r), "/v1/tokens"+inPath(r.PathValue("id"))
	if who.Name == "" {
		return errMissing
	}
	var answer struct{}
	switch given.Get("action") {
	case "revoke":
		if err := s.desk.ask(r.Context(), http.MethodPost, address+"/revoke", map[string]person{"person": person(who)}, &answer); err != nil {
			return err
		}
	case "change":
		wanted, ok := wishOf(given, who, false)
		if !ok {
			return s.showToken(w, r, who, true)
		}
		var refused *refusal
		if err := s.desk.ask(r.Context(), http.MethodPost, address, wanted, &answer); errors.As(err, &refused) && refused.status == http.StatusBadRequest {
			return s.showToken(w, r, who, true)
		} else if err != nil {
			return err
		}
	default:
		return unknown(w)
	}
	goTo(w, r, "/tokens")
	return nil
}
