//go:build wireinject

package di

import (
	"github.com/gin-gonic/gin"
	"github.com/google/wire"

	"github.com/goairix/app/internal/infrastructure/server/grpc"
	"github.com/goairix/app/internal/infrastructure/server/websocket"
	"github.com/goairix/app/internal/interfaces/http/router"
)

// Entry injectors run only after serviceEntries selects the corresponding business entry.
func wirePassport(app *App) func(*gin.Engine) {
	wire.Build(EntrySet, router.Passport)
	return nil
}

func wireUpload(app *App) func(*gin.Engine) {
	wire.Build(EntrySet, router.Upload)
	return nil
}

func wireFileGRPC(app *App) *grpc.Server {
	wire.Build(EntrySet)
	return nil
}

func wireWebSocket(app *App) *websocket.Server {
	wire.Build(EntrySet)
	return nil
}

func wireEvents(app *App) eventEntry {
	wire.Build(EntrySet)
	return eventEntry{}
}
