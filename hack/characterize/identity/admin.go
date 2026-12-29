// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// admin changes the realm through Keycloak's admin API, as the account
// keycloak.yaml creates.
type admin struct {
	base, token string
}

func (d driver) admin() (admin, error) {
	server, realm, ok := strings.Cut(d.issuer, "/realms/")
	if !ok {
		return admin{}, fmt.Errorf("the issuer %s names no realm", d.issuer)
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).PostForm(server+"/realms/master/protocol/openid-connect/token", url.Values{
		"grant_type": {"password"}, "client_id": {"admin-cli"}, "username": {"admin"}, "password": {"s3cr3t"},
	})
	if err != nil {
		return admin{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var answer struct {
		Token string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		return admin{}, err
	}
	if answer.Token == "" {
		return admin{}, fmt.Errorf("the administrator's login: status %d", res.StatusCode)
	}
	return admin{base: server + "/admin/realms/" + realm, token: answer.Token}, nil
}

// do sends a request with no body and reads the answer into v, when v is
// not nil.
func (a admin) do(method, path string, v any) error {
	req, err := http.NewRequest(method, a.base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s %s: status %d", method, path, res.StatusCode)
	}
	if v == nil {
		return nil
	}
	return json.NewDecoder(res.Body).Decode(v)
}

// id finds the one user or group that query selects.
func (a admin) id(path string, query url.Values) (string, error) {
	var found []struct {
		ID string `json:"id"`
	}
	if err := a.do(http.MethodGet, path+"?"+query.Encode(), &found); err != nil {
		return "", err
	}
	if len(found) != 1 {
		return "", fmt.Errorf("%s: %d found for %s", path, len(found), query.Encode())
	}
	return found[0].ID, nil
}

func (a admin) user(name string) (string, error) {
	return a.id("/users", url.Values{"username": {name}, "exact": {"true"}})
}

// move takes a user out of one group and puts them in another.
func (a admin) move(user, from, to string) error {
	u, err := a.user(user)
	if err != nil {
		return err
	}
	for _, step := range []struct{ method, group string }{{http.MethodDelete, from}, {http.MethodPut, to}} {
		g, err := a.id("/groups", url.Values{"search": {step.group}, "exact": {"true"}})
		if err != nil {
			return err
		}
		if err := a.do(step.method, "/users/"+u+"/groups/"+g, nil); err != nil {
			return err
		}
	}
	return nil
}

// logout ends every session of a user.
func (a admin) logout(user string) error {
	u, err := a.user(user)
	if err != nil {
		return err
	}
	return a.do(http.MethodPost, "/users/"+u+"/logout", nil)
}
