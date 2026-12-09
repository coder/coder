package coderd

import (
	"github.com/go-chi/chi/v5"

	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/codersdk"
)

// registerExperimentalOrganizationFoundationRoutes mounts the Foundations
// routes of an organization; r must already extract the organization
// parameter.
func (api *API) registerExperimentalOrganizationFoundationRoutes(r chi.Router) {
	r.Route("/foundations", func(r chi.Router) {
		r.Use(httpmw.RequireExperiment(api.Experiments, codersdk.ExperimentFoundations))
		r.Route("/{foundation}", func(r chi.Router) {
			r.Use(httpmw.ExtractFoundationParam(api.Database))
			r.Route("/versions/{version}", func(r chi.Router) {
				r.Use(httpmw.ExtractFoundationVersionParam(api.Database))
			})
			r.Route("/builds/{build}", func(r chi.Router) {
				r.Use(httpmw.ExtractFoundationBuildParam(api.Database))
			})
		})
	})
}
