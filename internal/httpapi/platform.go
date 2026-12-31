package httpapi

import (
	"slices"
	"sync"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// Fixed five-second buckets contain aggregate completions only.
type trafficBucket struct {
	Start            int64
	Requests, Errors int
	Output           int64
	TotalMS          float64
	models           map[string]*modelStats
}
type trafficTrend struct {
	mu     sync.Mutex
	points [61]trafficBucket
}

func (t *trafficTrend) add(now time.Time, d time.Duration, o *observation) {
	tick := now.Unix() / 5
	t.mu.Lock()
	defer t.mu.Unlock()
	p := &t.points[tick%int64(len(t.points))]
	if p.Start != tick*5 {
		*p = trafficBucket{Start: tick * 5}
	}
	if o.model != "" {
		if p.models == nil {
			p.models = make(map[string]*modelStats)
		}
		if p.models[o.model] == nil {
			p.models[o.model] = new(modelStats)
		}
		p.models[o.model].record(d, o)
	}
	p.Requests++
	p.TotalMS += float64(d) / float64(time.Millisecond)
	if o.outcome != "ok" {
		p.Errors++
	}
	if o.evidence.Kind == billing.Known {
		p.Output += o.evidence.Output
	}
}
func (t *trafficTrend) snapshot(now time.Time) []trafficBucket {
	out := make([]trafficBucket, len(t.points)-1)
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range out {
		tick := now.Unix()/5 - int64(len(out)-i)
		p := t.points[tick%int64(len(t.points))]
		if p.Start == tick*5 {
			out[i] = p
			out[i].models = nil
		} else {
			out[i].Start = tick * 5
		}
	}
	return out
}

func registerPlatform(admin *gin.RouterGroup, db *gorm.DB, models *model.Registry, admins map[string]bool, metrics *Metrics, extensions []WebExtension) {
	group := admin.Group("/platform", func(c *gin.Context) {
		if !admins[operator(c.Request.Context()).UserID] {
			writeAuthError(c, auth.ErrForbidden)
			return
		}
		c.Next()
	})
	for _, ext := range extensions {
		ext(admin, group)
	}
	group.GET("/diagnostics", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(200, metrics.diagnostics(time.Now()))
	})
	group.GET("/traffic", func(c *gin.Context) { c.JSON(200, metrics.trend.snapshot(time.Now())) })
	group.GET("/overview", func(c *gin.Context) {
		tx := db.WithContext(c.Request.Context())
		var users []struct {
			UserID, TenantID, Name, Slug, Role, Blocked string
			Web, Disabled, Paused                       bool
			Available, Held, Spent                      int64
			Models                                      []string `gorm:"-"`
		}
		var audit []struct {
			Actor, TenantID, Resource string
			Blocked                   bool
			CreatedAt                 time.Time
		}
		if err := tx.Raw(`SELECT m.user_id,m.tenant_id,u.name,t.slug,m.role,w.user_id IS NOT NULL AS web,
 coalesce(w.disabled,false) AS disabled,coalesce(w.paused,false) AS paused,
 coalesce(array_to_string(w.blocked,','),'') AS blocked,
 coalesce(a.available,0) AS available,coalesce(a.held,0) AS held,coalesce(a.spent,0) AS spent
 FROM memberships m JOIN tenants t ON t.id=m.tenant_id JOIN users u ON u.id=m.user_id
 LEFT JOIN web_accounts w ON w.user_id=m.user_id AND w.tenant_id=m.tenant_id
 LEFT JOIN accounts a ON a.tenant_id=m.tenant_id ORDER BY u.name,t.slug LIMIT 501`).Scan(&users).Error; err != nil {
			writeAuthError(c, auth.ErrUnavailable)
			return
		}
		more := len(users) > 500
		if more {
			users = users[:500]
		}
		for i := range users {
			users[i].Models = models.IDs(users[i].TenantID)
		}
		if err := tx.Raw("SELECT actor,tenant_id,resource,blocked,created_at FROM platform_audit ORDER BY id DESC LIMIT 20").Scan(&audit).Error; err != nil {
			writeAuthError(c, auth.ErrUnavailable)
			return
		}
		c.JSON(200, gin.H{"users": users, "audit": audit, "more": more, "business": len(extensions) > 0})
	})
	group.POST("/policy", func(c *gin.Context) {
		var in struct {
			Tenant, Resource string
			Blocked          *bool
		}
		if !decodeBody(c, &in, false) {
			return
		}
		if !auth.ValidID(in.Tenant) || in.Blocked == nil {
			writeAuthError(c, auth.ErrInvalid)
			return
		}
		ctx := c.Request.Context()
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			// Lock the exact session and membership again after the body read.
			if err := auth.NewPostgresStore(tx).CheckAdmin(ctx, operator(ctx)); err != nil {
				return err
			}
			var owner string
			if err := tx.Raw("SELECT user_id FROM web_accounts WHERE tenant_id=? FOR UPDATE", in.Tenant).Scan(&owner).Error; err != nil {
				return auth.ErrUnavailable
			}
			if owner == "" || admins[owner] {
				return auth.ErrForbidden
			}
			block := *in.Blocked
			var result *gorm.DB
			switch in.Resource {
			case "login":
				if block {
					// Serialize with login and revoke the active credential and all its delegations.
					if err := auth.NewService(auth.NewPostgresStore(tx)).RevokeOperator(ctx, in.Tenant, owner); err != nil {
						return err
					}
				}
				result = tx.Exec("UPDATE web_accounts SET disabled=? WHERE tenant_id=?", block, in.Tenant)
			case "inference":
				result = tx.Exec("UPDATE web_accounts SET paused=? WHERE tenant_id=?", block, in.Tenant)
			default:
				if !slices.Contains(models.IDs(in.Tenant), in.Resource) {
					return auth.ErrInvalid
				}
				result = tx.Exec(`UPDATE web_accounts SET blocked=CASE WHEN ? THEN
 array_append(array_remove(blocked,?::text),?::text) ELSE array_remove(blocked,?::text) END WHERE tenant_id=?`, block, in.Resource, in.Resource, in.Resource, in.Tenant)
			}
			if result.Error != nil || result.RowsAffected != 1 {
				return auth.ErrUnavailable
			}
			return tx.Exec("INSERT INTO platform_audit(actor,tenant_id,resource,blocked) VALUES(?,?,?,?)", operator(ctx).UserID, in.Tenant, in.Resource, block).Error
		})
		if err != nil {
			writeAuthError(c, err)
			return
		}
		c.Status(204)
	})
}
