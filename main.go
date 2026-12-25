// Command plugin lets people search for and request audiobooks inside Silo.
// An administrator approves them, and Chaptarr downloads them.
package main

import (
	"context"
	_ "embed"
	"errors"
	"strings"
	"sync/atomic"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"

	"github.com/13shaneo/silo-plugin-audiobook-requests/internal"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/audible"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/chaptarr"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/requests"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/silo"
	"github.com/13shaneo/silo-plugin-audiobook-requests/internal/web"
)

// version is set at build time.
var version string

//go:embed manifest.json
var manifest []byte

type settings struct{ values map[string]map[string]string }

func parse(entries []*pluginv1.ConfigEntry) settings {
	s := settings{values: map[string]map[string]string{}}
	for _, entry := range entries {
		fields := map[string]string{}
		for name, value := range entry.GetValue().GetFields() {
			fields[name] = value.GetStringValue()
		}
		s.values[entry.GetKey()] = fields
	}
	return s
}

func (s settings) chaptarr() *chaptarr.Client {
	return chaptarr.New(s.values["chaptarr"]["url"], s.values["chaptarr"]["api_key"])
}

func (s settings) silo() *silo.Client {
	return silo.New(s.values["silo"]["url"], s.values["silo"]["api_key"])
}

func (s settings) services() requests.Services {
	out := requests.Services{Catalog: audible.New(s.values["audible"]["region"])}
	// A nil client in an interface wouldn't be a nil interface.
	if c := s.chaptarr(); c != nil {
		out.Downloader = c
	}
	if c := s.silo(); c != nil {
		out.Library = c
	}
	return out
}

var current atomic.Pointer[requests.Services]

func configure(_ context.Context, entries []*pluginv1.ConfigEntry) error {
	services := parse(entries).services()
	current.Store(&services)
	return nil
}

func services() requests.Services {
	if s := current.Load(); s != nil {
		return *s
	}
	return parse(nil).services()
}

// service returns nil until Silo has connected its side.
func service() *requests.Service {
	if runtime.Host() == nil {
		return nil
	}
	return requests.New(hostState{}, services)
}

// hostState keeps the requests in Silo's database, encrypted by Silo.
type hostState struct{}

var errNoHost = errors.New("Silo hasn't connected to the plugin yet")

func (hostState) Read(ctx context.Context, key string) ([]byte, bool, error) {
	host := runtime.Host()
	if host == nil {
		return nil, false, errNoHost
	}
	return host.ReadInstanceState(ctx, key)
}

func (hostState) Update(ctx context.Context, key string, change func([]byte, bool) ([]byte, error)) error {
	host := runtime.Host()
	if host == nil {
		return errNoHost
	}
	return host.UpdateInstanceState(ctx, key, change)
}

type task struct {
	pluginv1.UnimplementedScheduledTaskServer
}

func (task) Run(ctx context.Context, _ *pluginv1.RunScheduledTaskRequest) (*pluginv1.RunScheduledTaskResponse, error) {
	s := service()
	if s == nil {
		return nil, errNoHost
	}
	return &pluginv1.RunScheduledTaskResponse{}, s.Tick(ctx)
}

// checks answers the Check Connection button in the settings.
type checks struct {
	pluginv1.UnimplementedConfigurationChecksServer
}

func (checks) TestConfiguration(ctx context.Context, req *pluginv1.TestConfigurationRequest) (*pluginv1.TestConfigurationResponse, error) {
	s := parse(req.GetConfig())
	chaptarr, silo := s.chaptarr(), s.silo()
	if chaptarr == nil && silo == nil {
		return &pluginv1.TestConfigurationResponse{Message: "Enter an address and an API key first."}, nil
	}
	// Silo doesn't say which section is being edited, so check every one that
	// is filled in. The messages name the service.
	var problems []string
	if chaptarr != nil {
		if err := chaptarr.Check(ctx); err != nil {
			problems = append(problems, internal.Sentence(err))
		}
	}
	if silo != nil {
		if err := silo.Check(ctx); err != nil {
			problems = append(problems, internal.Sentence(err))
		}
	}
	if len(problems) > 0 {
		return &pluginv1.TestConfigurationResponse{Message: strings.Join(problems, " ")}, nil
	}
	return &pluginv1.TestConfigurationResponse{Ok: true}, nil
}

func main() {
	runtime.ServeManifestWithOptions(manifest, version,
		runtime.CapabilityServers{HttpRoutes: &web.Server{Requests: service}, ScheduledTask: task{}},
		runtime.WithConfigure(configure),
		runtime.WithConfigurationChecks(checks{}),
	)
}
