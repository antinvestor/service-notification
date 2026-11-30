package business

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/layouts"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/util"
)

// Version list bounds.
const (
	DefaultLayoutVersionsLimit = 50
	MaxLayoutVersionsLimit     = 200
	// layoutWriteAttempts retries a change that lost the race for its version number.
	layoutWriteAttempts = 3
)

// LayoutView is the layout in force for the caller's partition.
type LayoutView struct {
	// Source is "partition" (its own), "inherited" (an ancestor partition's),
	// "default" (the platform layout) or "none".
	Source string `json:"source"`
	// PartitionID and Version identify the stored version in force (empty for the default).
	PartitionID string    `json:"partition_id,omitempty"`
	Version     int       `json:"version,omitempty"`
	Author      string    `json:"author,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitzero"`
	templating.Layout
}

// LayoutVersion is one stored version of the caller's partition's layout.
type LayoutVersion struct {
	Version int `json:"version"`
	// Action is "saved", "rolled_back" or "deleted" (deleted versions have no content).
	Action string `json:"action"`
	// SourceVersion is the version a rollback restored.
	SourceVersion int       `json:"source_version,omitempty"`
	Author        string    `json:"author,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	templating.Layout
}

// LayoutPreviewRequest renders a sample body in a layout.
type LayoutPreviewRequest struct {
	// Layout to preview; nil previews the layout in force.
	Layout *templating.Layout `json:"layout,omitempty"`
	// HTML, Text and Subject are template bodies rendered against Payload the way a
	// send renders them. An empty HTML uses a short sample.
	HTML    string         `json:"html,omitempty"`
	Text    string         `json:"text,omitempty"`
	Subject string         `json:"subject,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

// LayoutPreview is a rendered preview.
type LayoutPreview struct {
	HTML    string `json:"html"`
	Text    string `json:"text,omitempty"`
	Subject string `json:"subject,omitempty"`
	// Wrapped is false when the sample is a full document, which is sent as is.
	Wrapped bool `json:"wrapped"`
}

const sampleLayoutBody = `<h1 style="margin:0 0 12px 0;font-size:22px;">Hello {{.name}}</h1>` +
	`<p style="margin:0 0 12px 0;">This is how your emails look in this layout.</p>` +
	`<p style="margin:0;"><a href="https://example.com">A sample link</a></p>`

// LayoutBusiness manages the caller's partition's email layout.
type LayoutBusiness interface {
	Get(ctx context.Context) (*LayoutView, error)
	// Save stores the layout as the partition's next version and makes it the
	// partition's layout. An empty html uses the platform layout, so brand variables
	// alone are enough.
	Save(ctx context.Context, layout templating.Layout) (*LayoutView, error)
	Preview(ctx context.Context, req *LayoutPreviewRequest) (*LayoutPreview, error)
	Versions(ctx context.Context, limit int) ([]*LayoutVersion, error)
	// Rollback stores a copy of an earlier version as the partition's next version.
	Rollback(ctx context.Context, version int) (*LayoutView, error)
	// Delete removes the partition's own layout; its emails fall back to the parent
	// partition's layout, else the platform layout. Returns the layout now in force.
	Delete(ctx context.Context) (*LayoutView, error)
}

type layoutBusiness struct {
	repo     repository.LayoutRepository
	resolver *layouts.Resolver
}

// NewLayoutBusiness creates the email layout business.
func NewLayoutBusiness(repo repository.LayoutRepository, resolver *layouts.Resolver) LayoutBusiness {
	return &layoutBusiness{repo: repo, resolver: resolver}
}

// layoutScope returns the caller's partition and a context whose database scope is
// bound to it.
func layoutScope(ctx context.Context) (context.Context, repository.TemplateOwner, error) {
	owner, ok := callerTemplateOwner(ctx)
	if !ok {
		return ctx, owner, errNoPartitionScope()
	}
	scoped, err := partitionScoped(ctx)
	if err != nil {
		return ctx, owner, err
	}
	return scoped, owner, nil
}

func (lb *layoutBusiness) Get(ctx context.Context) (*LayoutView, error) {
	_, owner, err := layoutScope(ctx)
	if err != nil {
		return nil, err
	}
	resolved, err := lb.resolver.Resolve(ctx, owner.TenantID, owner.PartitionID)
	if err != nil {
		return nil, connect.NewError(connect.CodeUnavailable, "the email layout could not be resolved").WithCause(err)
	}
	return viewOf(resolved), nil
}

func viewOf(r layouts.Resolved) *LayoutView {
	return &LayoutView{
		Source: r.Source, PartitionID: r.PartitionID, Version: r.Version,
		Author: r.Author, CreatedAt: r.CreatedAt, Layout: r.Layout,
	}
}

func invalidLayout(err error) error {
	return withCause(connect.CodeInvalidArgument, err)
}

// withCause is a Connect error carrying err's message, with err kept as the cause
// (so callers can still find a *templating.LayoutError in it).
func withCause(code connect.Code, err error) error {
	return connect.NewError(code, err.Error()).WithCause(err)
}

func (lb *layoutBusiness) Save(ctx context.Context, layout templating.Layout) (*LayoutView, error) {
	if layout.HTML == "" {
		layout.HTML = templating.DefaultLayoutHTML()
	}
	if err := templating.ValidateLayout(layout); err != nil {
		return nil, invalidLayout(err)
	}
	return lb.append(ctx, func(row *models.EmailLayout) error {
		row.Action = models.LayoutActionSaved
		setContent(row, layout)
		return nil
	})
}

func (lb *layoutBusiness) Rollback(ctx context.Context, version int) (*LayoutView, error) {
	if version < 1 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "version must be 1 or more")
	}
	scoped, owner, err := layoutScope(ctx)
	if err != nil {
		return nil, err
	}
	source, err := lb.repo.Version(scoped, owner, version)
	if err != nil {
		if data.ErrorIsNoRows(err) {
			return nil, connect.NewError(connect.CodeNotFound, "no such layout version")
		}
		return nil, err
	}
	if source.Action == models.LayoutActionDeleted {
		return nil, connect.NewError(connect.CodeInvalidArgument, "that version deleted the layout; roll back to a version with content, or delete")
	}
	layout := layouts.LayoutOf(source)
	// The rules may have tightened since the version was saved.
	if err = templating.ValidateLayout(layout); err != nil {
		return nil, withCause(connect.CodeFailedPrecondition, err)
	}
	return lb.append(ctx, func(row *models.EmailLayout) error {
		row.Action = models.LayoutActionRolledBack
		row.SourceVersion = version
		setContent(row, layout)
		return nil
	})
}

func (lb *layoutBusiness) Delete(ctx context.Context) (*LayoutView, error) {
	return lb.append(ctx, func(row *models.EmailLayout) error {
		row.Action = models.LayoutActionDeleted
		return nil
	}, func(latest *models.EmailLayout) error {
		if latest == nil || latest.Action == models.LayoutActionDeleted {
			return connect.NewError(connect.CodeNotFound, "the partition has no layout of its own")
		}
		return nil
	})
}

func setContent(row *models.EmailLayout, layout templating.Layout) {
	row.HTML = layout.HTML
	row.TextHeader = layout.TextHeader
	row.TextFooter = layout.TextFooter
	brand := data.JSONMap{}
	if raw, err := json.Marshal(layout.Brand); err == nil {
		_ = json.Unmarshal(raw, &brand)
	}
	row.Brand = brand
}

// append writes the partition's next layout version, filled in by fill, retrying
// when a concurrent change took the version number, then drops the tenant's cached
// layouts and records the change.
func (lb *layoutBusiness) append(ctx context.Context, fill func(*models.EmailLayout) error,
	checks ...func(latest *models.EmailLayout) error) (*LayoutView, error) {
	scoped, owner, err := layoutScope(ctx)
	if err != nil {
		return nil, err
	}
	var row *models.EmailLayout
	for attempt := 1; ; attempt++ {
		latest, latestErr := lb.repo.Latest(scoped, owner)
		if latestErr != nil {
			return nil, latestErr
		}
		for _, check := range checks {
			if err = check(latest); err != nil {
				return nil, err
			}
		}
		next := 1
		if latest != nil {
			next = latest.LayoutVersion + 1
		}
		row = &models.EmailLayout{
			LayoutVersion: next,
			VersionKey:    models.EmailLayoutVersionKey(owner.TenantID, owner.PartitionID, next),
		}
		row.TenantID = owner.TenantID
		row.PartitionID = owner.PartitionID
		if err = fill(row); err != nil {
			return nil, err
		}
		err = lb.repo.Append(scoped, row)
		if err == nil {
			break
		}
		if !errors.Is(err, repository.ErrLayoutVersionTaken) || attempt == layoutWriteAttempts {
			if errors.Is(err, repository.ErrLayoutVersionTaken) {
				return nil, connect.NewError(connect.CodeAborted, "the layout was changed at the same time; try again")
			}
			return nil, err
		}
	}
	lb.resolver.Invalidate(ctx, owner.TenantID)

	util.Log(ctx).WithFields(map[string]any{
		"audit":          "email_layout",
		"action":         row.Action,
		"layout_version": row.LayoutVersion,
		"source_version": row.SourceVersion,
		"author":         row.CreatedBy,
		"tenant_id":      owner.TenantID,
		"partition_id":   owner.PartitionID,
		"at":             row.CreatedAt,
	}).Info("email layout changed")

	return lb.Get(ctx)
}

func (lb *layoutBusiness) Versions(ctx context.Context, limit int) ([]*LayoutVersion, error) {
	scoped, owner, err := layoutScope(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultLayoutVersionsLimit
	}
	limit = min(limit, MaxLayoutVersionsLimit)
	rows, err := lb.repo.Versions(scoped, owner, limit)
	if err != nil {
		return nil, err
	}
	out := make([]*LayoutVersion, 0, len(rows))
	for _, row := range rows {
		out = append(out, &LayoutVersion{
			Version: row.LayoutVersion, Action: row.Action, SourceVersion: row.SourceVersion,
			Author: row.CreatedBy, CreatedAt: row.CreatedAt, Layout: layouts.LayoutOf(row),
		})
	}
	return out, nil
}

func (lb *layoutBusiness) Preview(ctx context.Context, req *LayoutPreviewRequest) (*LayoutPreview, error) {
	var layout templating.Layout
	wraps := true
	if req.Layout != nil {
		layout = *req.Layout
		if layout.HTML == "" {
			layout.HTML = templating.DefaultLayoutHTML()
		}
		if err := templating.ValidateLayout(layout); err != nil {
			return nil, invalidLayout(err)
		}
	} else {
		view, err := lb.Get(ctx)
		if err != nil {
			return nil, err
		}
		layout = view.Layout
		wraps = view.Source != layouts.SourceNone
	}

	body := req.HTML
	if body == "" {
		body = sampleLayoutBody
	}
	payload := req.Payload
	if payload == nil {
		payload = map[string]any{"name": "Jane"}
	}
	// Samples render through templating.Render, under the same output caps and step
	// budget as a send, and the layout through WrapHTML and WrapText, under the
	// layout caps: a viewer cannot make a preview render without bound.
	render := func(kind, tmpl string) (string, error) {
		out, err := templating.Render(kind, tmpl, payload)
		if err != nil {
			return "", withCause(connect.CodeInvalidArgument, err)
		}
		return out, nil
	}
	html, err := render(templating.HTMLBodyType, body)
	if err != nil {
		return nil, err
	}
	out := &LayoutPreview{HTML: html}
	if req.Subject != "" {
		if out.Subject, err = render(models.ExtraKeySubject, req.Subject); err != nil {
			return nil, err
		}
	}
	if req.Text != "" {
		if out.Text, err = render(models.MessageBodyTextKey, req.Text); err != nil {
			return nil, err
		}
		if out.Text, err = templating.WrapText(layout, out.Text, out.Subject); err != nil {
			return nil, withCause(connect.CodeInvalidArgument, err)
		}
	}
	if !wraps || templating.IsFullDocument(html) {
		return out, nil
	}
	if out.HTML, err = templating.WrapHTML(layout, html, out.Subject); err != nil {
		return nil, withCause(connect.CodeInvalidArgument, err)
	}
	out.Wrapped = true
	return out, nil
}
