package enproxy

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/ccontavalli/enkit/lib/khttp/multiserver"
	"github.com/ccontavalli/enkit/lib/knetwork"
	"github.com/ccontavalli/enkit/lib/multierror"
)

type ListenerPlan struct {
	Generation uint64
	Entries    []ListenerPlanEntry
}

type ListenerRef struct {
	Name         string
	Key          string
	BindConfig   string
	BindAssigned string
	Muxes        []string
}

type ListenerPlanEntry struct {
	ChangeOperation multiserver.ChangeOperation
	Current         ListenerRef
	Desired         ListenerRef
	SocketReused    bool
	Message         string
}

type ListenerStatus struct {
	Current           ListenerRef
	TLSMode           string
	Redirect          string
	SourceLegacyFlags bool
	Message           string
}

type ListenerError struct {
	Listener  ListenerRef
	Operation string
	Message   string
}

func (ep *Enproxy) listenerPlan(desired []normalizedListenerSpec) (ListenerPlan, error) {
	ep.mu.Lock()
	server := ep.server
	current := append([]normalizedListenerSpec(nil), ep.listeners...)
	ep.mu.Unlock()
	handlers := map[string]http.Handler{}
	for _, spec := range desired {
		handlers[spec.Name] = http.NotFoundHandler()
	}
	listenerMods, err := listenerModifiers(desired, handlers)
	if err != nil {
		return ListenerPlan{}, err
	}
	if server == nil {
		server = multiserver.New()
	}

	plan, err := server.Plan(listenerMods...)
	if err != nil {
		return ListenerPlan{}, err
	}
	changes := plan.Changes()
	currentByName := listenerSpecsByName(current)
	desiredByName := listenerSpecsByName(desired)

	entries := make([]ListenerPlanEntry, 0, len(changes))
	for _, change := range changes {
		entry := ListenerPlanEntry{
			ChangeOperation: change.Operation,
			SocketReused:    change.Operation == multiserver.ChangeOperationReload,
			Message:         change.Message,
		}
		if change.Operation != multiserver.ChangeOperationOpen {
			currentName := change.PreviousName
			currentKey := change.PreviousListenerKey
			currentBind := change.PreviousBind
			if currentName == "" {
				currentName = change.Name
				currentKey = change.ListenerKey
				currentBind = change.Bind
			}
			entry.Current = ListenerRef{
				Name:         currentName,
				Key:          currentKey,
				BindConfig:   currentBind,
				BindAssigned: listenerActualBind(server, currentName),
				Muxes:        append([]string{}, currentByName[currentName].Muxes...),
			}
		}
		if change.Operation != multiserver.ChangeOperationClose {
			desiredSpec := desiredByName[change.Name]
			entry.Desired = ListenerRef{
				Name:       change.Name,
				Key:        change.ListenerKey,
				BindConfig: change.Bind,
				Muxes:      append([]string{}, desiredSpec.Muxes...),
			}
		}
		entries = append(entries, entry)
	}
	return ListenerPlan{Generation: plan.Generation(), Entries: entries}, nil
}

func listenerStatuses(specs []normalizedListenerSpec, server *multiserver.MultiServer) []ListenerStatus {
	statuses := make([]ListenerStatus, 0, len(specs))
	for _, spec := range specs {
		actual := listenerActualBind(server, spec.Name)
		message := "listener is configured but not currently bound"
		if actual != "" {
			message = fmt.Sprintf("listener is bound at %s", actual)
		}
		statuses = append(statuses, ListenerStatus{
			Current: ListenerRef{
				Name:         spec.Name,
				Key:          knetwork.ListenerKey(spec.Name, spec.Bind),
				BindConfig:   spec.Bind,
				BindAssigned: actual,
				Muxes:        append([]string{}, spec.Muxes...),
			},
			TLSMode:           spec.TLSMode,
			Redirect:          spec.Redirect.Mode,
			SourceLegacyFlags: spec.Synthetic,
			Message:           message,
		})
	}
	return statuses
}

func listenerErrorsFromApplyError(err error) []ListenerError {
	if err == nil {
		return nil
	}

	appendError := func(out []ListenerError, err error) []ListenerError {
		if err == nil {
			return out
		}
		var serverErr *multiserver.ServerError
		if !errors.As(err, &serverErr) {
			return append(out, ListenerError{
				Message: fmt.Sprintf("listener apply failed: %v", err),
			})
		}

		location := serverErr.ListenerKey
		if serverErr.Bind != "" {
			location = serverErr.Bind
		}
		return append(out, ListenerError{
			Listener: ListenerRef{
				Name:       serverErr.Name,
				Key:        serverErr.ListenerKey,
				BindConfig: serverErr.Bind,
			},
			Operation: string(serverErr.Operation),
			Message:   fmt.Sprintf("listener %q failed to %s on %s: %v", serverErr.Name, serverErr.Operation, location, serverErr.Err),
		})
	}

	errs := []ListenerError{}
	if multi, ok := err.(multierror.MultiError); ok {
		for _, child := range multi {
			errs = appendError(errs, child)
		}
	} else {
		errs = appendError(errs, err)
	}
	if len(errs) == 0 {
		errs = append(errs, ListenerError{
			Message: fmt.Sprintf("listener apply failed: %v", err),
		})
	}
	return errs
}

func listenerActualBind(server *multiserver.MultiServer, name string) string {
	if server == nil {
		return ""
	}
	return server.Addr(name)
}
