package main

import (
	"database/sql"
	"errors"

	"github.com/dazhongzong/agentflow/internal/auth"
	"github.com/dazhongzong/agentflow/internal/governance"
	"github.com/dazhongzong/agentflow/internal/httpapi"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func businessRoutes(db *gorm.DB, b *governance.Business) httpapi.WebExtension {
	return func(admin, platform *gin.RouterGroup) {
		handle := func(action string) gin.HandlerFunc {
			return func(c *gin.Context) {
				ctx := c.Request.Context()
				actor := httpapi.WebOperator(ctx)
				var edit governance.Edit
				var withdraw struct{ Version int64 }
				var review struct {
					Version  int64
					Decision string
				}
				switch action {
				case "review":
					if !httpapi.WebBody(c, &review) {
						return
					}
				case "withdraw":
					if !httpapi.WebBody(c, &withdraw) {
						return
					}
				case "submit", "preview":
					if !httpapi.WebBody(c, &edit) {
						return
					}
				}
				var result any
				err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
					if e := auth.NewPostgresStore(tx).CheckAdmin(ctx, actor); e != nil {
						return e
					}
					conn, ok := tx.Statement.ConnPool.(*sql.Tx)
					if !ok {
						return auth.ErrUnavailable
					}
					var err error
					switch action {
					case "review":
						result, err = b.Review(ctx, conn, httpapi.WebBearer(c), review.Version, review.Decision)
					case "withdraw":
						err = b.Withdraw(ctx, conn, actor.UserID, withdraw.Version)
					case "view":
						result, err = b.View(ctx, conn)
					default:
						result, err = b.Edit(ctx, conn, actor.UserID, edit, action == "submit")
					}
					return err
				})
				switch {
				case err == nil:
					c.JSON(200, result)
				case errors.Is(err, governance.ErrConflict):
					c.JSON(409, gin.H{"error": gin.H{"message": "版本已变化或正在发布，请刷新"}})
				case errors.Is(err, auth.ErrInvalid):
					c.JSON(400, gin.H{"error": gin.H{"message": "请检查授权、实例、配额上限及变更内容"}})
				case errors.Is(err, governance.Denied), errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrUnauthenticated):
					c.JSON(403, gin.H{"error": gin.H{"message": "没有可审批的提案或权限不足"}})
				default:
					c.Status(503)
				}
			}
		}
		platform.GET("/config", handle("view"))
		platform.POST("/config/withdraw", handle("withdraw"))
		platform.POST("/config/preview", handle("preview"))
		platform.POST("/config/submit", handle("submit"))
		admin.POST("/config/review", handle("review"))
	}
}
