module github.com/exclavenetwork/exclave-core/v5

go 1.27.4

require (
	github.com/adrg/xdg v0.5.3
	github.com/aead/chacha20 v0.0.0-20180709150244-8b13a72661da
	github.com/anytls/sing-anytls v0.0.13
	github.com/apernet/quic-go v0.67.1-0.20261229013026-da3c4c8ccae4
	github.com/dgryski/go-camellia v0.0.0-20191119043421-69a8a13fb23d
	github.com/enfein/mieru/v3 v3.41.0
	github.com/exclavenetwork/hysteria/core/v2 v2.14.1-1
	github.com/exclavenetwork/hysteria/extras/v2 v2.14.1-1
	github.com/exclavenetwork/reality v0.0.0-20261229232108-9b6c8c3ace19
	github.com/exclavenetwork/sing-juicity v0.3.3
	github.com/exclavenetwork/sing-shadowquic v0.0.0-20261230110816-3e5db185a8c7
	github.com/golang-collections/go-datastructures v0.0.0-20150211160725-59788d5eb259
	github.com/golang/protobuf v1.5.4
	github.com/google/go-cmp v0.7.0
	github.com/gorilla/websocket v1.5.4-0.20250319132907-e064f32e3674
	github.com/miekg/dns v1.1.75
	github.com/pires/go-proxyproto v0.16.0
	github.com/quic-go/quic-go v0.67.0
	github.com/refraction-networking/utls v1.8.3-0.20261118233537-360383f893fb
	github.com/sagernet/sing v0.9.7-0.20261230095658-58e6c43ce4bb
	github.com/sagernet/sing-mux v0.3.10-0.20261230102415-5a3948a84c7e
	github.com/sagernet/sing-quic v0.7.2-0.20261230081637-f9ebbd469c9a
	github.com/sagernet/sing-shadowsocks v0.2.9-0.20261229102106-fe6915e413ab
	github.com/sagernet/sing-shadowsocks2 v0.2.2-0.20261229102047-b7c6f2b799f3
	github.com/sagernet/sing-snell v0.0.0-20261130040758-408285b2f496
	github.com/seiflotfy/cuckoofilter v0.0.0-20240715131351-a2f2c23f1771
	github.com/stretchr/testify v1.12.1
	github.com/v2fly/BrowserBridge v0.0.0-20210430233438-0570fc1d7d08
	github.com/v2fly/ss-bloomring v0.0.0-20210312155135-28617310f63e
	github.com/v2fly/struc v0.0.0-20241227015403-8e8fa1badfd6
	github.com/yosida95/uritemplate/v3 v3.0.2
	go.uber.org/mock v0.6.0
	go4.org/netipx v0.0.0-20260823151212-3075585bcbeb
	golang.org/x/crypto v0.62.0
	golang.org/x/net v0.65.0
	golang.org/x/sync v0.25.0
	golang.org/x/sys v0.51.0
	golang.zx2c4.com/wireguard v0.0.0-20261024220952-b3bc704ef0ee
	google.golang.org/grpc v1.86.0
	google.golang.org/protobuf v1.36.12
	gvisor.dev/gvisor v0.0.0-20261230075105-b7ef2534a0ae
	h12.io/socks v1.0.3
	lukechampine.com/blake3 v1.5.3
)

// https://github.com/HyNetworks/quic-go/pull/11
replace github.com/apernet/quic-go => github.com/exclavenetwork/apernet-quic-go v0.67.1-0.20261230002046-cd2eac74227c

require (
	github.com/andybalholm/brotli v1.3.0 // indirect
	github.com/dgryski/go-metro v0.0.0-20261221200824-6a3bdc26b9cd // indirect
	github.com/gofrs/uuid/v5 v5.5.1 // indirect
	github.com/google/btree v1.1.3 // indirect
	github.com/hashicorp/yamux v0.1.2 // indirect
	github.com/klauspost/compress v1.21.0 // indirect
	github.com/klauspost/cpuid/v2 v2.4.2 // indirect
	github.com/lunixbochs/struc v0.0.0-20241101090106-8d528fa2c543 // indirect
	github.com/metacubex/utls v1.9.0-alpha.1 // indirect
	github.com/molecule-man/go-brrr v1.3.1 // indirect
	github.com/pion/transport/v5 v5.1.7 // indirect
	github.com/puzpuzpuz/xsync/v4 v4.6.0 // indirect
	github.com/quic-go/qpack v0.6.0 // indirect
	github.com/riobard/go-bloom v0.0.0-20200614022211-cdc8013cb5b3 // indirect
	github.com/sagernet/quic-go v0.66.0-sing-box-mod.1 // indirect
	github.com/sagernet/smux v1.5.50-sing-box-mod.1 // indirect
	github.com/xtaci/smux v1.5.64 // indirect
	github.com/xtaci/xlib-go v1.0.10-0.20261224205032-a2d9abc2c24c // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/exp v0.0.0-20261221221335-b60be12c2001 // indirect
	golang.org/x/text v0.45.0 // indirect
	golang.org/x/time v0.16.0 // indirect
	golang.zx2c4.com/wintun v0.0.0-20230126152724-0fa3db229ce2 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20261221170044-6871568f69e5 // indirect
)
