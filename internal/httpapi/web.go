package httpapi

import (
	"context"
	"crypto/rand"
	"embed"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/billing"
	"github.com/dazhongzong/agentflow/internal/model"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
	"golang.org/x/time/rate"
	"gorm.io/gorm"
)

//go:embed web/*
var assets embed.FS

func RegisterWeb(r *gin.Engine, db *gorm.DB, models *model.Registry, service *auth.Service, metrics *Metrics) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	platformID := strings.ToLower(os.Getenv("AF_PLATFORM_ADMIN_ID"))
	if platformID != "" && !auth.ValidID(platformID) {
		return errors.New("invalid AF_PLATFORM_ADMIN_ID")
	}
	var ids []string
	if err := db.WithContext(ctx).Table("web_accounts").Pluck("tenant_id", &ids).Error; err != nil {
		return err
	}
	for _, id := range ids {
		models.GrantMock(id)
	}
	for path, file := range map[string]string{"/": "index.html", "/app.js": "app.js", "/stream.mjs": "stream.mjs", "/style.css": "style.css"} {
		data, err := assets.ReadFile("web/" + file)
		if err != nil {
			return err
		}
		r.GET(path, func(c *gin.Context) {
			c.Header("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
			c.Header("Cache-Control", "no-store")
			c.Data(200, map[string]string{"/": "text/html; charset=utf-8", "/app.js": "text/javascript; charset=utf-8", "/stream.mjs": "text/javascript; charset=utf-8", "/style.css": "text/css"}[path], data)
		})
	}
	limit := rate.NewLimiter(3, 8)
	slots := make(chan struct{}, 2)
	for _, action := range []string{"register", "login"} {
		r.POST("/api/v1/"+action, func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			if c.ContentType() != "application/json" {
				c.AbortWithStatus(415)
				return
			}
			if !limit.Allow() {
				c.AbortWithStatus(429)
				return
			}
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			default:
				c.AbortWithStatus(429)
				return
			}
			ctx, cancel := context.WithTimeout(c.Request.Context(), authTimeout)
			defer cancel()
			rc := http.NewResponseController(c.Writer)
			if rc.SetReadDeadline(time.Now().Add(authTimeout)) != nil {
				c.AbortWithStatus(500)
				return
			}
			var in struct{ Name, Password string }
			if !decodeBody(c, &in, false) {
				return
			}
			if len(in.Password) < 10 || len(in.Password) > 72 || len(in.Name) > 64 || in.Name == "" {
				writeAuthError(c, auth.ErrInvalid)
				return
			}
			const ttl = time.Hour
			var issued auth.IssuedOperator
			if action == "register" {
				hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), bcrypt.DefaultCost)
				if err != nil {
					writeAuthError(c, err)
					return
				}
				err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					var err error
					issued, err = auth.NewService(auth.NewPostgresStore(tx)).Bootstrap(ctx, "demo-"+strings.ToLower(rand.Text()), in.Name, ttl)
					if err != nil {
						return err
					}
					if _, err = billing.New(tx).OpenAccount(ctx, issued.TenantID, 100000); err != nil {
						return err
					}
					return tx.Exec("INSERT INTO web_accounts(user_id,tenant_id,password_hash) VALUES(?,?,?)", issued.UserID, issued.TenantID, hash).Error
				})
				if err != nil {
					writeAuthError(c, err)
					return
				}
				models.GrantMock(issued.TenantID)
			} else {
				var row struct {
					UserID, TenantID string
					PasswordHash     []byte
				}
				res := db.WithContext(ctx).Raw("SELECT w.* FROM web_accounts w JOIN users u ON u.id=w.user_id JOIN memberships m USING(tenant_id,user_id) WHERE u.name=? AND m.role='admin' AND NOT w.disabled", in.Name).Scan(&row)
				if res.Error != nil {
					writeAuthError(c, auth.ErrUnavailable)
					return
				}
				if res.RowsAffected == 0 || bcrypt.CompareHashAndPassword(row.PasswordHash, []byte(in.Password)) != nil {
					writeAuthError(c, auth.ErrUnauthenticated)
					return
				}
				var err error
				err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					var enabled bool
					if err := tx.Raw("SELECT NOT disabled FROM web_accounts WHERE user_id=? FOR UPDATE", row.UserID).Scan(&enabled).Error; err != nil || !enabled {
						return auth.ErrUnauthenticated
					}
					issued, err = auth.NewService(auth.NewPostgresStore(tx)).ReissueOperator(ctx, row.TenantID, row.UserID, ttl)
					return err
				})
				if err != nil {
					writeAuthError(c, err)
					return
				}
			}
			c.JSON(200, issued)
		})
	}
	admin := r.Group("/api/v1", keyAPI{service}.requireOperator)
	registerPlatform(admin, db, models, platformID, metrics)
	admin.POST("/logout", func(c *gin.Context) {
		ctx := c.Request.Context()
		a := operator(ctx)
		if err := service.Logout(ctx, a); err != nil {
			writeAuthError(c, err)
			return
		}
		c.Status(204)
	})
	admin.GET("/billing", func(c *gin.Context) {
		ctx := c.Request.Context()
		tenant := operator(ctx).TenantID
		var account billing.Account
		var policy struct {
			Paused  bool
			Blocked string
		}
		var rows []struct {
			RequestID, Model, State           string
			CreatedAt                         time.Time
			Amount                            int64
			Charge, InputTokens, OutputTokens *int64
		}
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Raw("SELECT initial,available,held,spent FROM accounts WHERE tenant_id=? FOR SHARE", tenant).Take(&account).Error; err != nil {
				return err
			}
			if err := tx.Raw("SELECT paused,array_to_string(blocked,',') AS blocked FROM web_accounts WHERE tenant_id=?", tenant).Scan(&policy).Error; err != nil {
				return err
			}
			return tx.Raw(`SELECT request_id,model,r.created_at,state,amount,charge,input_tokens,output_tokens
 FROM requests r JOIN reservations USING(tenant_id,request_id)
 LEFT JOIN LATERAL (SELECT input_tokens,output_tokens FROM usage_records u WHERE u.tenant_id=r.tenant_id AND u.request_id=r.request_id ORDER BY source DESC LIMIT 1) usage ON true
 WHERE tenant_id=? ORDER BY r.created_at DESC LIMIT 50`, tenant).Scan(&rows).Error
		})
		if err != nil {
			writeAuthError(c, auth.ErrUnavailable)
			return
		}
		key := auth.KeyPrincipal{Blocked: policy.Blocked}
		ids := slices.DeleteFunc(models.IDs(tenant), key.Blocks)
		if policy.Paused {
			ids = nil
		}
		c.JSON(200, gin.H{"account": account, "rows": rows, "models": ids, "platform": operator(ctx).UserID == platformID, "paused": policy.Paused})
	})
	return nil
}
