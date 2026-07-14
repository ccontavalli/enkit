package oauth

import (
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"github.com/ccontavalli/enkit/lib/khttp/kcookie"
	"github.com/ccontavalli/enkit/lib/multierror"
	"github.com/ccontavalli/enkit/lib/token"
	"log"
	"math/rand"
	"net/http"
	"reflect"
)

// MultiOauth chains supplementary authenticators followed by one required
// authenticator into a single login flow.
//
// Every authenticator in OptAuth runs in order. Their identities are collected
// in AuthData.Identities, but they do not issue the final credential cookie.
// RequiredAuth runs last, supplies AuthData.Creds, and owns the final cookie.
// The OptAuth name is historical: the identities are supplementary to the final
// credentials, but each configured authentication step is performed.
type MultiOauth struct {
	RequiredAuth   *Authenticator
	OptAuth        []*Authenticator
	Enc            []*token.TypeEncoder
	LoginModifiers []LoginModifier
}

// MultiOAuthState is the encrypted state carried between authenticators in a
// MultiOauth flow. Extra contains the application state supplied at login.
type MultiOAuthState struct {
	CurrentFlow   int
	OptIdentities []Identity
	Extra         interface{}
}

// NewState wraps application state in a fresh MultiOauth flow state.
func (mo *MultiOauth) NewState(Extra interface{}) *MultiOAuthState {
	return &MultiOAuthState{
		Extra: Extra,
	}
}

var errStateNotType = errors.New("state did not match")

func (mo *MultiOauth) decodeString(state string) (*MultiOAuthState, error) {
	var errs []error
	for _, enc := range mo.Enc {
		var loginState LoginState
		if _, err := enc.Decode(context.Background(), []byte(state), &loginState); err != nil {
			errs = append(errs, fmt.Errorf("%v, was %s expected %s, err %v", errStateNotType, reflect.TypeOf(state), reflect.TypeOf(&MultiOAuthState{}), err))
		}
		if s, ok := loginState.State.(MultiOAuthState); ok {
			return &s, nil
		}
	}
	return nil, multierror.New(errs)
}

// decodeState returns a new state for a fresh flow or decodes callback state.
func (mo *MultiOauth) decodeState(r *http.Request) (*MultiOAuthState, error) {
	query := r.URL.Query()
	state := query.Get("state")
	// No state means fresh flow
	if state == "" {
		return &MultiOAuthState{}, nil
	}
	return mo.decodeString(state)
}

// authenticator will return the specified oauth.Authenticator from MultiOAuthState.CurrentFlow.
// If the index matches the final optional authenticator, it will return the required one.
func (mo *MultiOauth) authenticator(state *MultiOAuthState) *Authenticator {
	if state.CurrentFlow >= len(mo.OptAuth) {
		return mo.RequiredAuth
	}
	return mo.OptAuth[state.CurrentFlow]
}

// ExtractAuth validates the current callback without issuing the final
// credential cookie.
//
// For a supplementary callback, ExtractAuth saves the identity in encrypted
// flow state, redirects to the next authenticator, and returns empty AuthData
// with a nil error. For the required callback, it returns terminal credentials,
// the original application state, and all supplementary identities.
func (mo *MultiOauth) ExtractAuth(w http.ResponseWriter, r *http.Request) (AuthData, error) {
	flowState, err := mo.decodeState(r)
	if err != nil {
		return AuthData{}, err
	}
	a := mo.authenticator(flowState)
	data, err := a.ExtractAuth(w, r)
	if err != nil {
		return AuthData{}, err
	}
	// This is the terminal condition.
	if a == mo.RequiredAuth {
		data.Identities = flowState.OptIdentities
		data.State = flowState.Extra
		return data, nil
	}
	flowState.OptIdentities = append(flowState.OptIdentities, data.Creds.Identity)
	flowState.CurrentFlow += 1
	data.State = flowState
	if err := mo.PerformLogin(w, r, append(mo.LoginModifiers, WithState(data.State))...); err != nil {
		http.Error(w, "oauth failed, no idea why, ask someone to look at the logs", http.StatusUnauthorized)
		log.Printf("ERROR - could not perform login - %s", err)
		return AuthData{}, err
	}
	return AuthData{}, nil
}

// PerformAuth handles the current callback and issues the required
// authenticator's credential cookie when the terminal step is reached. An
// intermediate step returns empty AuthData with a nil error after redirecting to
// the next authenticator.
func (mo *MultiOauth) PerformAuth(w http.ResponseWriter, r *http.Request, mods ...kcookie.Modifier) (AuthData, error) {
	data, err := mo.ExtractAuth(w, r)
	if err != nil || data.Creds == nil {
		return data, err
	}
	return mo.RequiredAuth.SetAuthCookie(data, w, mods...)
}

// PerformLogin starts or continues the MultiOauth flow at its current
// authenticator. Target, application state, and login modifiers are propagated
// through every step.
func (mo *MultiOauth) PerformLogin(w http.ResponseWriter, r *http.Request, lm ...LoginModifier) error {
	mo.LoginModifiers = lm
	options := LoginModifiers(lm).Apply(&LoginOptions{})

	// If the passed in state does not match what we want, pack in the previous state to unpack later.
	state, ok := options.State.(*MultiOAuthState)
	if !ok {
		state = mo.NewState(options.State)
		options.State = state
	}
	// If the passed in options are not already a flow state, pack them up to unpack later.
	a := mo.authenticator(state)
	// Override just in case we had to pack it in, login apply works in FIFO.
	lm = append(lm, WithState(options.State))
	return a.PerformLogin(w, r, lm...)
}

// GetCredentialsFromRequest validates the final credential cookie using the
// required authenticator. Supplementary authenticators do not issue session
// cookies.
func (mo *MultiOauth) GetCredentialsFromRequest(r *http.Request) (*CredentialsCookie, string, error) {
	return mo.RequiredAuth.GetCredentialsFromRequest(r)
}

func init() {
	gob.Register(MultiOAuthState{})
}

// NewMultiOAuth constructs a chained login that runs opts in order and required
// last. The required authenticator supplies the final credentials and cookie;
// identities from opts are returned as supplementary AuthData.Identities.
func NewMultiOAuth(rng *rand.Rand, required *Authenticator, opts ...*Authenticator) *MultiOauth {
	var encs []*token.TypeEncoder
	for _, v := range opts {
		encs = append(encs, v.authEncoder)
	}
	encs = append(encs, required.authEncoder)
	return &MultiOauth{
		RequiredAuth: required,
		OptAuth:      opts,
		Enc:          encs,
	}
}
