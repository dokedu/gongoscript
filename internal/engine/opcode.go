package engine

// Opcodes are process-local: snapshots store PCs and recompile the source.
type opcode uint8

const (
	opInvalid opcode = iota
	opLiteral
	opDup
	opPair
	opDrop
	opSave
	opRestore
	opGeneratorStart
	opLocal
	opDeclare
	opFn
	opScope
	opLeave
	opClone
	opLet
	opConst
	opVar
	opLoad
	opLookup
	opStore
	opAppend
	opExtend
	opMerge
	opObjectRest
	opRest
	opSpreadCall
	opUnpair
	opRotate
	opTemplate
	opUnsupported
	opClass
	opConstructor
	opMethodDef
	opAccessor
	opField
	opDefine
	opDeleteSuper
	opObject
	opArray
	opGet
	opMethod
	opSet
	opOptional
	opOptionalMethod
	opReceiver
	opMemberKey
	opDestructure
	opStringify
	opKey
	opOptionalDelete
	opDeleteName
	opDelete
	opInc
	opUnary
	opBinary
	opJump
	opFalse
	opAnd
	opOr
	opNullish
	opClosure
	opNew
	opCall
	opReturn
	opYield
	opAwait
	opTry
	opFinally
	opNormal
	opCloseError
	opComplete
	opBranch
	opEndtry
	opThrow
)

// Only these instructions take their opcode directly from syntax.
func syntaxOpcode(name string) opcode {
	switch name {
	case "let":
		return opLet
	case "var":
		return opVar
	case "const":
		return opConst
	case "store":
		return opStore
	case "return":
		return opReturn
	case "drop":
		return opDrop
	case "throw":
		return opThrow
	case "call":
		return opCall
	case "new":
		return opNew
	case "&&":
		return opAnd
	case "||":
		return opOr
	case "??":
		return opNullish
	default:
		panic("unknown syntax opcode: " + name)
	}
}
