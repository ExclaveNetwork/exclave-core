package ssh

import (
	net "github.com/exclavenetwork/exclave-core/v5/common/net"
	_ "github.com/exclavenetwork/exclave-core/v5/common/protoext"
	protoreflect "google.golang.org/protobuf/reflect/protoreflect"
	protoimpl "google.golang.org/protobuf/runtime/protoimpl"
	reflect "reflect"
	sync "sync"
	unsafe "unsafe"
)

const (
	// Verify that this generated code is sufficiently up-to-date.
	_ = protoimpl.EnforceVersion(20 - protoimpl.MinVersion)
	// Verify that runtime/protoimpl is sufficiently up-to-date.
	_ = protoimpl.EnforceVersion(protoimpl.MaxVersion - 20)
)

type Config struct {
	state                   protoimpl.MessageState `protogen:"open.v1"`
	Address                 *net.IPOrDomain        `protobuf:"bytes,1,opt,name=address,proto3" json:"address,omitempty"`
	Port                    uint32                 `protobuf:"varint,2,opt,name=port,proto3" json:"port,omitempty"`
	User                    string                 `protobuf:"bytes,3,opt,name=user,proto3" json:"user,omitempty"`
	Password                *string                `protobuf:"bytes,4,opt,name=password,proto3,oneof" json:"password,omitempty"`
	PrivateKey              string                 `protobuf:"bytes,5,opt,name=private_key,json=privateKey,proto3" json:"private_key,omitempty"`
	PrivateKeyPassphrase    *string                `protobuf:"bytes,6,opt,name=private_key_passphrase,json=privateKeyPassphrase,proto3,oneof" json:"private_key_passphrase,omitempty"`
	HostKey                 string                 `protobuf:"bytes,7,opt,name=host_key,json=hostKey,proto3" json:"host_key,omitempty"`
	HostKeyAlgorithms       []string               `protobuf:"bytes,8,rep,name=host_key_algorithms,json=hostKeyAlgorithms,proto3" json:"host_key_algorithms,omitempty"`
	ClientVersion           string                 `protobuf:"bytes,9,opt,name=client_version,json=clientVersion,proto3" json:"client_version,omitempty"`
	UserLevel               uint32                 `protobuf:"varint,10,opt,name=user_level,json=userLevel,proto3" json:"user_level,omitempty"`
	KeepaliveInterval       uint32                 `protobuf:"varint,11,opt,name=keepalive_interval,json=keepaliveInterval,proto3" json:"keepalive_interval,omitempty"`
	SkipHostKeyVerification bool                   `protobuf:"varint,12,opt,name=skip_host_key_verification,json=skipHostKeyVerification,proto3" json:"skip_host_key_verification,omitempty"`
	unknownFields           protoimpl.UnknownFields
	sizeCache               protoimpl.SizeCache
}

func (x *Config) Reset() {
	*x = Config{}
	mi := &file_proxy_ssh_config_proto_msgTypes[0]
	ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
	ms.StoreMessageInfo(mi)
}

func (x *Config) String() string {
	return protoimpl.X.MessageStringOf(x)
}

func (*Config) ProtoMessage() {}

func (x *Config) ProtoReflect() protoreflect.Message {
	mi := &file_proxy_ssh_config_proto_msgTypes[0]
	if x != nil {
		ms := protoimpl.X.MessageStateOf(protoimpl.Pointer(x))
		if ms.LoadMessageInfo() == nil {
			ms.StoreMessageInfo(mi)
		}
		return ms
	}
	return mi.MessageOf(x)
}

// Deprecated: Use Config.ProtoReflect.Descriptor instead.
func (*Config) Descriptor() ([]byte, []int) {
	return file_proxy_ssh_config_proto_rawDescGZIP(), []int{0}
}

func (x *Config) GetAddress() *net.IPOrDomain {
	if x != nil {
		return x.Address
	}
	return nil
}

func (x *Config) GetPort() uint32 {
	if x != nil {
		return x.Port
	}
	return 0
}

func (x *Config) GetUser() string {
	if x != nil {
		return x.User
	}
	return ""
}

func (x *Config) GetPassword() string {
	if x != nil && x.Password != nil {
		return *x.Password
	}
	return ""
}

func (x *Config) GetPrivateKey() string {
	if x != nil {
		return x.PrivateKey
	}
	return ""
}

func (x *Config) GetPrivateKeyPassphrase() string {
	if x != nil && x.PrivateKeyPassphrase != nil {
		return *x.PrivateKeyPassphrase
	}
	return ""
}

func (x *Config) GetHostKey() string {
	if x != nil {
		return x.HostKey
	}
	return ""
}

func (x *Config) GetHostKeyAlgorithms() []string {
	if x != nil {
		return x.HostKeyAlgorithms
	}
	return nil
}

func (x *Config) GetClientVersion() string {
	if x != nil {
		return x.ClientVersion
	}
	return ""
}

func (x *Config) GetUserLevel() uint32 {
	if x != nil {
		return x.UserLevel
	}
	return 0
}

func (x *Config) GetKeepaliveInterval() uint32 {
	if x != nil {
		return x.KeepaliveInterval
	}
	return 0
}

func (x *Config) GetSkipHostKeyVerification() bool {
	if x != nil {
		return x.SkipHostKeyVerification
	}
	return false
}

var File_proxy_ssh_config_proto protoreflect.FileDescriptor

const file_proxy_ssh_config_proto_rawDesc = "" +
	"\n" +
	"\x16proxy/ssh/config.proto\x12\x16exclave.core.proxy.ssh\x1a common/protoext/extensions.proto\x1a\x18common/net/address.proto\"\xa6\x04\n" +
	"\x06Config\x12=\n" +
	"\aaddress\x18\x01 \x01(\v2#.exclave.core.common.net.IPOrDomainR\aaddress\x12\x12\n" +
	"\x04port\x18\x02 \x01(\rR\x04port\x12\x12\n" +
	"\x04user\x18\x03 \x01(\tR\x04user\x12\x1f\n" +
	"\bpassword\x18\x04 \x01(\tH\x00R\bpassword\x88\x01\x01\x12\x1f\n" +
	"\vprivate_key\x18\x05 \x01(\tR\n" +
	"privateKey\x129\n" +
	"\x16private_key_passphrase\x18\x06 \x01(\tH\x01R\x14privateKeyPassphrase\x88\x01\x01\x12\x19\n" +
	"\bhost_key\x18\a \x01(\tR\ahostKey\x12.\n" +
	"\x13host_key_algorithms\x18\b \x03(\tR\x11hostKeyAlgorithms\x12%\n" +
	"\x0eclient_version\x18\t \x01(\tR\rclientVersion\x12\x1d\n" +
	"\n" +
	"user_level\x18\n" +
	" \x01(\rR\tuserLevel\x12-\n" +
	"\x12keepalive_interval\x18\v \x01(\rR\x11keepaliveInterval\x12;\n" +
	"\x1askip_host_key_verification\x18\f \x01(\bR\x17skipHostKeyVerification:\x13\x82\xb5\x18\x0f\n" +
	"\boutbound\x12\x03sshB\v\n" +
	"\t_passwordB\x19\n" +
	"\x17_private_key_passphraseB\x82\x01\n" +
	"0com.github.exclavenetwork.exclave.core.proxy.sshP\x01Z3github.com/exclavenetwork/exclave-core/v5/proxy/ssh\xaa\x02\x16Exclave.Core.Proxy.SSHb\x06proto3"

var (
	file_proxy_ssh_config_proto_rawDescOnce sync.Once
	file_proxy_ssh_config_proto_rawDescData []byte
)

func file_proxy_ssh_config_proto_rawDescGZIP() []byte {
	file_proxy_ssh_config_proto_rawDescOnce.Do(func() {
		file_proxy_ssh_config_proto_rawDescData = protoimpl.X.CompressGZIP(unsafe.Slice(unsafe.StringData(file_proxy_ssh_config_proto_rawDesc), len(file_proxy_ssh_config_proto_rawDesc)))
	})
	return file_proxy_ssh_config_proto_rawDescData
}

var file_proxy_ssh_config_proto_msgTypes = make([]protoimpl.MessageInfo, 1)
var file_proxy_ssh_config_proto_goTypes = []any{
	(*Config)(nil),         // 0: exclave.core.proxy.ssh.Config
	(*net.IPOrDomain)(nil), // 1: exclave.core.common.net.IPOrDomain
}
var file_proxy_ssh_config_proto_depIdxs = []int32{
	1, // 0: exclave.core.proxy.ssh.Config.address:type_name -> exclave.core.common.net.IPOrDomain
	1, // [1:1] is the sub-list for method output_type
	1, // [1:1] is the sub-list for method input_type
	1, // [1:1] is the sub-list for extension type_name
	1, // [1:1] is the sub-list for extension extendee
	0, // [0:1] is the sub-list for field type_name
}

func init() { file_proxy_ssh_config_proto_init() }
func file_proxy_ssh_config_proto_init() {
	if File_proxy_ssh_config_proto != nil {
		return
	}
	file_proxy_ssh_config_proto_msgTypes[0].OneofWrappers = []any{}
	type x struct{}
	out := protoimpl.TypeBuilder{
		File: protoimpl.DescBuilder{
			GoPackagePath: reflect.TypeOf(x{}).PkgPath(),
			RawDescriptor: unsafe.Slice(unsafe.StringData(file_proxy_ssh_config_proto_rawDesc), len(file_proxy_ssh_config_proto_rawDesc)),
			NumEnums:      0,
			NumMessages:   1,
			NumExtensions: 0,
			NumServices:   0,
		},
		GoTypes:           file_proxy_ssh_config_proto_goTypes,
		DependencyIndexes: file_proxy_ssh_config_proto_depIdxs,
		MessageInfos:      file_proxy_ssh_config_proto_msgTypes,
	}.Build()
	File_proxy_ssh_config_proto = out.File
	file_proxy_ssh_config_proto_goTypes = nil
	file_proxy_ssh_config_proto_depIdxs = nil
}
