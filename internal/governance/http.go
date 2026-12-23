package governance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

const path = "/api/v1/admin/routes/"

func (s *Service) Register(r *gin.Engine) {
	RegisterPools(r, map[string]*Service{s.poolID(): s})
}

func RegisterPools(r *gin.Engine, pools map[string]*Service) {
	limiter := rate.NewLimiter(8, 12)
	slots := make(chan struct{}, 3)
	r.POST(path+":action", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if !limiter.Allow() {
			c.Status(429)
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			c.Status(429)
			return
		}
		values := c.Request.Header.Values("Authorization")
		if len(values) != 1 || !strings.HasPrefix(values[0], "Bearer ") || len(values[0]) > 160 {
			c.Status(403)
			return
		}
		rc := http.NewResponseController(c.Writer)
		if rc.SetReadDeadline(time.Now().Add(2*time.Second)) != nil {
			c.Status(500)
			return
		}
		defer rc.SetReadDeadline(time.Time{})
		d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 2048))
		d.DisallowUnknownFields()
		var in Input
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF {
			c.Status(400)
			return
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		token := values[0][7:]
		action := c.Param("action")
		if action == "list_pools" {
			var names []string
			for id, svc := range pools {
				tx, err := svc.DB.BeginTx(ctx, nil)
				if err != nil {
					c.Status(403)
					return
				}
				_, err = identify(ctx, tx, token, id)
				tx.Rollback()
				if err == nil {
					names = append(names, id)
				}
			}
			if len(names) == 0 {
				c.Status(403)
				return
			}
			sort.Strings(names)
			c.JSON(200, Reply{Pools: names})
			return
		}
		id := in.PoolID
		if id == "" {
			id = "mock"
		}
		s := pools[id]
		if s == nil {
			c.Status(403)
			return
		}
		out, err := s.Do(ctx, token, action, in)
		if err != nil {
			c.Status(403)
			return
		}
		c.JSON(200, out)
	})
}

func Call(ctx context.Context, addr, secret, action string, in Input) (Reply, error) {
	host, port, err := net.SplitHostPort(addr)
	ip, e := netip.ParseAddr(host)
	n, pe := strconv.ParseUint(port, 10, 16)
	if err != nil || e != nil || pe != nil || n == 0 || !ip.IsLoopback() || ip.Zone() != "" || strings.ContainsAny(action, "/?#%") || action == "" {
		return Reply{}, Denied
	}
	data, err := json.Marshal(in)
	if err != nil {
		return Reply{}, Denied
	}
	req, err := http.NewRequestWithContext(ctx, "POST", "http://"+addr+path+action, bytes.NewReader(data))
	if err != nil {
		return Reply{}, Denied
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	client := http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("no redirect") }}
	res, err := client.Do(req)
	if err != nil {
		return Reply{}, Denied
	}
	defer res.Body.Close()
	var out Reply
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 128<<10)).Decode(&out) != nil {
		return Reply{}, Denied
	}
	return out, nil
}
