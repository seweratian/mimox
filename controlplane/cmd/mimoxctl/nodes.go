package main

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/seweratian/mimox/controlplane/api/wire"
)

// solo has the library run one own node alone, or itself again. It applies
// from the next connect.
func (c cli) solo(ctx context.Context, args []string) error {
	id, err := profileID(args[0])
	if err != nil {
		return err
	}
	var node *wire.ID
	if args[1] != "off" {
		n, err := nodeID(args[1])
		if err != nil {
			return err
		}
		node = &n
	}
	return c.show(ctx, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": id, "soloNode": node})
}

// primary makes a group the one the home page controls.
func (c cli) primary(ctx context.Context, args []string) error {
	id, err := profileID(args[0])
	if err != nil {
		return err
	}
	return c.show(ctx, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": id, "primaryGroup": args[1]})
}

// place puts a node on the map by hand, or leaves it to MimoX again. The
// daemon checks the place.
func (c cli) place(ctx context.Context, args []string) error {
	if len(args) != 2 && len(args) != 5 {
		return errUsage
	}
	id, err := nodeID(args[0])
	if err != nil {
		return err
	}
	if len(args) == 2 && args[1] == "auto" {
		return c.show(ctx, http.MethodPost, "/v1/nodes/place", map[string]any{"nodeId": id, "place": nil})
	}
	place := map[string]any{"country": args[1]}
	if len(args) == 5 {
		lat, errLat := strconv.ParseFloat(args[3], 64)
		lon, errLon := strconv.ParseFloat(args[4], 64)
		if errLat != nil || errLon != nil {
			return errors.New("latitude and longitude must be decimal degrees")
		}
		place["city"], place["lat"], place["lon"] = args[2], lat, lon
	}
	return c.show(ctx, http.MethodPost, "/v1/nodes/place", map[string]any{"nodeId": id, "place": place})
}

// locate looks up where a node of a profile exits.
func (c cli) locate(ctx context.Context, args []string) error {
	refresh := len(args) == 3 && args[2] == "--refresh"
	if len(args) != 2 && !refresh {
		return errUsage
	}
	request, err := nodeOfProfile(args)
	if err != nil {
		return err
	}
	request["mode"], request["refresh"] = "exit", refresh
	return c.show(ctx, http.MethodPost, "/v1/nodes/location", request)
}

func (c cli) tryXray(ctx context.Context, args []string) error {
	request, err := nodeOfProfile(args)
	if err != nil {
		return err
	}
	return c.show(ctx, http.MethodPost, "/v1/nodes/try-xray", request)
}

func nodeOfProfile(args []string) (map[string]any, error) {
	profile, err := profileID(args[0])
	if err != nil {
		return nil, err
	}
	node, err := nodeID(args[1])
	if err != nil {
		return nil, err
	}
	return map[string]any{"profileId": profile, "nodeId": node}, nil
}

func nodeID(raw string) (wire.ID, error) {
	id, err := profileID(raw)
	if err != nil {
		return 0, errors.New("node ID must be a positive decimal integer")
	}
	return id, nil
}
