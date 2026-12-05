package acceptance

import (
	"net/http"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"
)

// world is the spec's synthetic matter on the real core: firm "Example Law LLC",
// matter "Sample v. Placeholder" in Testcounty, client Avery Sample, opposing party
// Riley Placeholder, and coretest's attorney as the responsible attorney (Jordan
// Testwell style fixture firm from batch 1).
type world struct {
	Matter, Number, County   string
	Avery, Riley, RileyParty string
	Firm                     map[string]string
	AttorneyName             string
	OpenedOn                 string
}

func (k *kit) world() world {
	k.t.Helper()
	return k.worldOpened(time.Now().UTC().Format(time.DateOnly))
}

// worldOpened is world with a fixed matter opened_on (core does not let it change later).
func (k *kit) worldOpened(openedOn string) world {
	k.t.Helper()
	a := k.Admin
	w := world{
		Firm: map[string]string{
			"firm.name": "Example Law LLC", "firm.address": "100 Main St, Testville, MO 65000",
			"firm.phone": "+15555550100", "firm.email": "office@example.test",
			"firm.website": "https://example.test", "firm.time_zone": "America/Chicago",
		},
		AttorneyName: k.Attorney.Name,
		OpenedOn:     openedOn,
	}
	for key, v := range w.Firm {
		a.Must(http.StatusOK, "PATCH", "/api/v1/settings/"+key, map[string]any{"value": v})
	}
	w.County = k.id(a.Must(http.StatusCreated, "POST", "/api/v1/counties", map[string]any{"name": "Testcounty", "state": "MO"}))
	w.Matter = k.id(a.Must(http.StatusCreated, "POST", "/api/v1/matters", map[string]any{
		"name": "Sample v. Placeholder", "practice_area_id": k.PracticeArea,
		"billing_type": "hourly", "opened_on": openedOn, "case_number": "CV-26-001",
		"court": "Circuit Court", "county_id": w.County, "client_position": "Petitioner",
		"responsible_attorney_user_id": k.Attorney.ID,
	}))
	var m struct {
		Number string `json:"number"`
	}
	k.coreJSON(coretest.Admin, "/api/v1/matters/"+w.Matter, &m)
	w.Number = m.Number
	w.Avery = k.id(a.Must(http.StatusCreated, "POST", "/api/v1/contacts", map[string]any{
		"kind": "person", "given_name": "Avery", "family_name": "Sample",
	}))
	a.Must(http.StatusCreated, "POST", "/api/v1/contact-emails", map[string]any{
		"contact_id": w.Avery, "email": "avery.sample@example.test", "label": "Home", "primary": true,
	})
	a.Must(http.StatusCreated, "POST", "/api/v1/contact-addresses", map[string]any{
		"contact_id": w.Avery, "label": "Home", "primary": true,
		"line1": "1 Test Way", "line2": "Apt 2", "city": "Testville", "region": "MO", "postal_code": "65001",
	})
	a.Must(http.StatusCreated, "POST", "/api/v1/matter-parties", map[string]any{
		"matter_id": w.Matter, "contact_id": w.Avery, "role": "client", "primary": true,
	})
	w.Riley = k.id(a.Must(http.StatusCreated, "POST", "/api/v1/contacts", map[string]any{
		"kind": "person", "given_name": "Riley", "family_name": "Placeholder",
	}))
	served := k.id(a.Must(http.StatusCreated, "POST", "/api/v1/contact-addresses", map[string]any{
		"contact_id": w.Riley, "label": "Home", "primary": true,
		"line1": "5 Other St", "city": "Testville", "region": "MO", "postal_code": "65002",
	}))
	w.RileyParty = k.id(a.Must(http.StatusCreated, "POST", "/api/v1/matter-parties", map[string]any{
		"matter_id": w.Matter, "contact_id": w.Riley, "role": "opposing party",
		"primary": true, "service_address_id": served,
	}))
	return w
}
