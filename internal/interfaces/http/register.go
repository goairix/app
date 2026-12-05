package http

import "github.com/gin-gonic/gin"

// HandlerRegistry holds only the routes selected by the application's business entries.
type HandlerRegistry struct{ Routes []func(*gin.Engine) }
