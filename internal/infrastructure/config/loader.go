package config

import (
	configclient "github.com/goairix/config"
	etcdsource "github.com/goairix/config/source/etcd"
	"github.com/spf13/viper"
)

type LoadResult = configclient.Result[Config]

// Load publishes the initial snapshot and returns the handle used for hot updates.
func Load(path string) (*LoadResult, error) {
	result, err := configclient.Load(path, decodeConfig)
	if err != nil {
		return nil, err
	}
	Publish(result.Config)
	return result, nil
}

// decodeConfig 在合并本地和配置中心后应用环境变量。
func decodeConfig(v *viper.Viper) (*Config, error) {
	var appConfig AppConfig
	app := section(v, "app")
	appBindEnv(app)
	if err := app.Unmarshal(&appConfig); err != nil {
		return nil, err
	}

	var serverConfig Server
	server := section(v, "server")
	serverBindEnv(server)
	if err := server.Unmarshal(&serverConfig); err != nil {
		return nil, err
	}

	var grpcClientConfig GRPCClient
	if err := section(v, "grpc_client").Unmarshal(&grpcClientConfig); err != nil {
		return nil, err
	}

	var gatewayConfig Gateway
	gateway := section(v, "gateway")
	gatewayBindEnv(gateway)
	if err := gateway.Unmarshal(&gatewayConfig); err != nil {
		return nil, err
	}

	var securityConfig Security
	security := section(v, "security")
	securityBindEnv(security)
	if err := security.Unmarshal(&securityConfig); err != nil {
		return nil, err
	}

	var databaseConfig DatabaseConfig
	database := section(v, "database")
	databaseBindEnv(database)
	if err := database.Unmarshal(&databaseConfig); err != nil {
		return nil, err
	}

	var redisConfig Redis
	redis := section(v, "redis")
	redisBindEnv(redis)
	if err := redis.Unmarshal(&redisConfig); err != nil {
		return nil, err
	}

	var cacheConfig Cache
	cache := section(v, "cache")
	cacheBindEnv(cache)
	if err := cache.Unmarshal(&cacheConfig); err != nil {
		return nil, err
	}

	var messageQueueConfig MessageQueue
	messageQueue := section(v, "message_queue")
	messageQueueBindEnv(messageQueue)
	if err := messageQueue.Unmarshal(&messageQueueConfig); err != nil {
		return nil, err
	}

	var etcdConfig Etcd
	etcd := section(v, "etcd")
	etcdBindEnv(etcd)
	if err := etcd.Unmarshal(&etcdConfig); err != nil {
		return nil, err
	}

	var storageConfig Storage
	storage := section(v, "storage")
	storageBindEnv(storage)
	if err := storage.Unmarshal(&storageConfig); err != nil {
		return nil, err
	}

	var fileConfig FileConfig
	fileSection := section(v, "file")
	fileBindEnv(fileSection)
	if err := fileSection.Unmarshal(&fileConfig); err != nil {
		return nil, err
	}

	var monitorConfig Monitor
	monitor := section(v, "monitor")
	monitorBindEnv(monitor)
	if err := monitor.Unmarshal(&monitorConfig); err != nil {
		return nil, err
	}

	var thirdPartyConfig ThirdParty
	thirdParty := section(v, "third_party")
	thirdPartyBindEnv(thirdParty)
	if err := thirdParty.Unmarshal(&thirdPartyConfig); err != nil {
		return nil, err
	}

	configCenter, err := decodeConfigCenter(v)
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		ConfigCenter: configCenter,
		App:          appConfig,
		Server:       serverConfig,
		GRPCClient:   grpcClientConfig,
		Gateway:      gatewayConfig,
		Security:     securityConfig,
		Database:     databaseConfig,
		Redis:        redisConfig,
		Cache:        cacheConfig,
		MessageQueue: messageQueueConfig,
		Etcd:         etcdConfig,
		Storage:      storageConfig,
		File:         fileConfig,
		Monitor:      monitorConfig,
		ThirdParty:   thirdPartyConfig,
	}

	return cfg, nil
}

func section(v *viper.Viper, name string) *viper.Viper {
	sub := v.Sub(name)
	if sub == nil {
		sub = viper.New()
	}
	sub.AllowEmptyEnv(true)
	return sub
}

func decodeConfigCenter(v *viper.Viper) (*ConfigCenterConfig, error) {
	center, err := configclient.DecodeCenter(v)
	if err != nil {
		return nil, err
	}
	settings, err := etcdsource.Decode(v.Sub("config_center.etcd"))
	if err != nil {
		return nil, err
	}
	if center == nil && settings == nil {
		return nil, nil
	}
	cfg := &ConfigCenterConfig{Etcd: settings}
	if center != nil {
		cfg.Type = center.Type
	}
	return cfg, nil
}
