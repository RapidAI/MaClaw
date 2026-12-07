package desktopd

// PublishStatus describes how this desktopd publishes its screen addresses.
// The Hub admin reads it to tell an operator whether the picture address
// the desktop hands out can be dialed from the Hub - a desktop installed
// from the GUI publishes a loopback address on purpose, and only a node
// tunnel can carry it.
type PublishStatus struct {
	// AdvertiseHost is the public API name of this desktop.
	AdvertiseHost string `json:"advertise_host"`
	// PublicBase is the base address the session URLs are built on.
	PublicBase string `json:"public_base"`
	// Intranet marks a desktop the user installed from the GUI.
	Intranet bool `json:"intranet"`
	// PublishBind is the address the container's browser and screen ports
	// are published on.
	PublishBind string `json:"publish_bind"`
	// HubLinkEnrolled reports whether the desktop's own Hub link is live.
	HubLinkEnrolled bool `json:"hub_link_enrolled"`
	// Publishable reports whether the desktop can name an address at all.
	Publishable bool `json:"publishable"`
	// Detail explains a desktop that cannot name one.
	Detail string `json:"detail,omitempty"`
}

// PublishStatus reports the addresses this desktop publishes.
func (s *Service) PublishStatus() PublishStatus {
	out := PublishStatus{}
	if s == nil {
		out.Detail = "the desktop service is not ready"
		return out
	}
	out.Intranet = s.Intranet
	out.AdvertiseHost = s.advertiseHostOrEmpty()
	if bind, err := s.publishBind(); err == nil {
		out.PublishBind = bind
	}
	if s.HubLink != nil {
		out.HubLinkEnrolled = s.HubLink.Status().Enrolled
	}
	base, err := s.publicBase()
	if err != nil {
		out.Detail = err.Error()
		return out
	}
	out.PublicBase = base
	out.Publishable = true
	return out
}
