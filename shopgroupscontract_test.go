package nilda

const groupsAgentReason = "the owner sets plans, members and members-only products through the memberships plugin's own " +
	"abilities, reads a product's lock on the shop's, and opens one there; this is how the plugin tells the shop"

// shopGroupsV1 is door D8 (SHOP_GROUPS.md): customer groups, their prices, their members until a moment, and the products
// only they may buy or see. One shop answers, so a failure blocks. Experimental until its first plugin ships on it.
var shopGroupsV1 = contractDef{
	name:   ContractShopGroups,
	status: ContractExperimental,
	description: "Customer groups another plugin keeps in the shop (SHOP_GROUPS.md): a group's percent off and own prices, its " +
		"members until a moment, and the products only they may buy or see — write commands, keyed, kept with the plugin that " +
		"wrote them. The shop prices and locks by its own rules, so a stopped plugin opens nothing: members run out, locks stay.",
	methods: []methodDef{
		{ContractMethod{Name: GroupsGroupSet, AnsweredBy: "provider", RetryClass: "answer", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Write:       &ContractWrite{Record: GroupRecord, Undo: GroupsGroupRemove, Emits: EventCustomerGroupSet},
			Description: "EXPERIMENTAL. Make a customer group, or write one of the caller's whole: its name, a percent off everything and its own price for named items (at most 200). A buyer in several groups pays the lowest single price; reductions are never added together."},
			GroupRequest{}, GroupWriteAnswer{}},
		{ContractMethod{Name: GroupsGroupRemove, AnsweredBy: "provider", RetryClass: "answer", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Write:       &ContractWrite{Record: GroupRecord, Emits: EventCustomerGroupRemoved},
			Description: "EXPERIMENTAL. Take one of the caller's groups away with its prices and members. A product lock that named it stays, closed to whoever only that group let in."},
			UndoInput{}, GroupWriteAnswer{}},
		{ContractMethod{Name: GroupsMemberSet, AnsweredBy: "provider", RetryClass: "answer", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Write:       &ContractWrite{Record: GroupMemberRecord, Undo: GroupsMemberEnd, Emits: EventGroupMemberSet},
			Description: "EXPERIMENTAL. Put an account in a group until valid_until (at most 31 days ahead: a longer membership is written again before then), or move that moment. A revision not above the one the shop holds is refused stale."},
			GroupMemberRequest{}, GroupWriteAnswer{}},
		{ContractMethod{Name: GroupsMemberEnd, AnsweredBy: "provider", RetryClass: "answer", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Write:       &ContractWrite{Record: GroupMemberRecord, Emits: EventGroupMemberEnded},
			Description: "EXPERIMENTAL. Take an account out of a group now. It may be put back with a higher revision."},
			GroupMemberEndRequest{}, GroupWriteAnswer{}},
		{ContractMethod{Name: GroupsAccessSet, AnsweredBy: "provider", RetryClass: "answer", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Write:       &ContractWrite{Record: ProductAccessRecord, Undo: GroupsAccessRemove, Emits: EventProductAccessSet},
			Description: "EXPERIMENTAL. Lock a product to the caller's groups: buy (everybody sees it, only a member buys it) or hidden (only a member sees it). Naming no group closes it to everybody. The shop holds the lock at the basket and at every checkout, and keeps it when the plugin is gone."},
			ProductAccessRequest{}, GroupWriteAnswer{}},
		{ContractMethod{Name: GroupsAccessRemove, AnsweredBy: "provider", RetryClass: "answer", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Write:       &ContractWrite{Record: ProductAccessRecord, Emits: EventProductAccessRemoved},
			Description: "EXPERIMENTAL. Open a product the caller locked to everybody."},
			UndoInput{}, GroupWriteAnswer{}},
		{ContractMethod{Name: GroupsRead, AnsweredBy: "provider", RetryClass: "failure", Fallback: "block",
			Idempotent: true, Agent: "none", AgentReason: groupsAgentReason,
			Description: "EXPERIMENTAL. The groups and product locks the caller wrote, as the shop holds them now. A lock the owner opened in the shop is not in it."},
			GroupsReadRequest{}, GroupsReadAnswer{}},
	},
}
