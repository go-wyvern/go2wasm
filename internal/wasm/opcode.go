package wasm

// Value types and the empty block type.
const (
	I32     byte = 0x7f
	I64     byte = 0x7e
	F32     byte = 0x7d
	F64     byte = 0x7c
	FuncRef byte = 0x70
	Empty   byte = 0x40
)

// Core instructions used by the emitter.
const (
	Unreachable  byte = 0x00
	Block        byte = 0x02
	Loop         byte = 0x03
	If           byte = 0x04
	Else         byte = 0x05
	End          byte = 0x0b
	Br           byte = 0x0c
	BrIf         byte = 0x0d
	BrTable      byte = 0x0e
	Return       byte = 0x0f
	Call         byte = 0x10
	CallIndirect byte = 0x11
	Drop         byte = 0x1a
	Select       byte = 0x1b
	LocalGet     byte = 0x20
	LocalSet     byte = 0x21
	LocalTee     byte = 0x22
	GlobalGet    byte = 0x23
	GlobalSet    byte = 0x24
	TableSet     byte = 0x26

	I32Load    byte = 0x28
	I64Load    byte = 0x29
	F32Load    byte = 0x2a
	F64Load    byte = 0x2b
	I32Load8S  byte = 0x2c
	I32Load8U  byte = 0x2d
	I32Load16S byte = 0x2e
	I32Load16U byte = 0x2f
	I32Store   byte = 0x36
	I64Store   byte = 0x37
	F32Store   byte = 0x38
	F64Store   byte = 0x39
	I32Store8  byte = 0x3a
	I32Store16 byte = 0x3b
	MemorySize byte = 0x3f
	MemoryGrow byte = 0x40

	I32Const byte = 0x41
	I64Const byte = 0x42
	F32Const byte = 0x43
	F64Const byte = 0x44

	I32Eqz byte = 0x45
	I32Eq  byte = 0x46
	I32Ne  byte = 0x47
	I32LtS byte = 0x48
	I32LtU byte = 0x49
	I32GtS byte = 0x4a
	I32GtU byte = 0x4b
	I32LeS byte = 0x4c
	I32LeU byte = 0x4d
	I32GeS byte = 0x4e
	I32GeU byte = 0x4f
	I64Eq  byte = 0x51
	I64Ne  byte = 0x52
	I64LtS byte = 0x53
	I64LtU byte = 0x54
	I64GtS byte = 0x55
	I64GtU byte = 0x56
	I64LeS byte = 0x57
	I64LeU byte = 0x58
	I64GeS byte = 0x59
	I64GeU byte = 0x5a
	F32Eq  byte = 0x5b
	F32Ne  byte = 0x5c
	F32Lt  byte = 0x5d
	F32Gt  byte = 0x5e
	F32Le  byte = 0x5f
	F32Ge  byte = 0x60
	F64Eq  byte = 0x61
	F64Ne  byte = 0x62
	F64Lt  byte = 0x63
	F64Gt  byte = 0x64
	F64Le  byte = 0x65
	F64Ge  byte = 0x66

	I32Clz      byte = 0x67
	I32Ctz      byte = 0x68
	I32Popcnt   byte = 0x69
	I32Add      byte = 0x6a
	I32Sub      byte = 0x6b
	I32Mul      byte = 0x6c
	I32DivS     byte = 0x6d
	I32DivU     byte = 0x6e
	I32RemS     byte = 0x6f
	I32RemU     byte = 0x70
	I32And      byte = 0x71
	I32Or       byte = 0x72
	I32Xor      byte = 0x73
	I32Shl      byte = 0x74
	I32ShrS     byte = 0x75
	I32ShrU     byte = 0x76
	I32Rotl     byte = 0x77
	I64Clz      byte = 0x79
	I64Ctz      byte = 0x7a
	I64Popcnt   byte = 0x7b
	I64Add      byte = 0x7c
	I64Sub      byte = 0x7d
	I64Mul      byte = 0x7e
	I64DivS     byte = 0x7f
	I64DivU     byte = 0x80
	I64RemS     byte = 0x81
	I64RemU     byte = 0x82
	I64And      byte = 0x83
	I64Or       byte = 0x84
	I64Xor      byte = 0x85
	I64Shl      byte = 0x86
	I64ShrS     byte = 0x87
	I64ShrU     byte = 0x88
	I64Rotl     byte = 0x89
	F32Neg      byte = 0x8c
	F32Add      byte = 0x92
	F32Sub      byte = 0x93
	F32Mul      byte = 0x94
	F32Div      byte = 0x95
	F32Min      byte = 0x96
	F32Max      byte = 0x97
	F64Abs      byte = 0x99
	F64Neg      byte = 0x9a
	F64Ceil     byte = 0x9b
	F64Floor    byte = 0x9c
	F64Trunc    byte = 0x9d
	F64Nearest  byte = 0x9e
	F64Sqrt     byte = 0x9f
	F64Add      byte = 0xa0
	F64Sub      byte = 0xa1
	F64Mul      byte = 0xa2
	F64Div      byte = 0xa3
	F64Min      byte = 0xa4
	F64Max      byte = 0xa5
	F64Copysign byte = 0xa6

	I32WrapI64     byte = 0xa7
	I64ExtendI32S  byte = 0xac
	I64ExtendI32U  byte = 0xad
	F32ConvertI32S byte = 0xb2
	F32ConvertI32U byte = 0xb3
	F32ConvertI64S byte = 0xb4
	F32ConvertI64U byte = 0xb5
	F32DemoteF64   byte = 0xb6
	F64ConvertI32S byte = 0xb7
	F64ConvertI32U byte = 0xb8
	F64ConvertI64S byte = 0xb9
	F64ConvertI64U byte = 0xba
	F64PromoteF32  byte = 0xbb

	I32ReinterpretF32 byte = 0xbc
	I64ReinterpretF64 byte = 0xbd
	F32ReinterpretI32 byte = 0xbe
	F64ReinterpretI64 byte = 0xbf

	TruncSat byte = 0xfc // prefix for non-trapping float-to-integer conversions

	RefNull byte = 0xd0
	RefFunc byte = 0xd2
)
