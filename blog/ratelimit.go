package main

import (
	"sync"
	"time"
)

// RateLimiter 是进程内的滑动窗口限流器。单机够用（2 核 2G 一台机）。
type RateLimiter struct {
	mu   sync.Mutex
	hits map[string][]int64
}

func NewRateLimiter() *RateLimiter {
	r := &RateLimiter{hits: map[string][]int64{}}
	go func() {
		for range time.Tick(10 * time.Minute) {
			r.mu.Lock()
			now := time.Now().Unix()
			for k, v := range r.hits {
				if len(v) == 0 || now-v[len(v)-1] > 3600 {
					delete(r.hits, k)
				}
			}
			r.mu.Unlock()
		}
	}()
	return r
}

// Allow 判断 key 在 window 内是否还没超过 limit 次；没超过就记一次。
func (r *RateLimiter) Allow(key string, limit int, window time.Duration) bool {
	now := time.Now().Unix()
	cutoff := now - int64(window.Seconds())
	r.mu.Lock()
	defer r.mu.Unlock()
	list := r.hits[key]
	// 丢掉窗口外的旧记录
	i := 0
	for i < len(list) && list[i] <= cutoff {
		i++
	}
	list = list[i:]
	if len(list) >= limit {
		r.hits[key] = list
		return false
	}
	r.hits[key] = append(list, now)
	return true
}

// Reset 清空某 key（验证成功后给该 key 松绑）
func (r *RateLimiter) Reset(key string) {
	r.mu.Lock()
	delete(r.hits, key)
	r.mu.Unlock()
}
