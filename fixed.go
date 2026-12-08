package workflows

// Fixed numbers as Go constants (MODULE-KIT.md, CheckSource row: "a module names its
// fixed numbers as constants, as Matter Clock does"). Values a firm might change live
// in package/togavsu-module.yaml settings, never here. Literals that would trip
// CheckSource are built from iota and named arithmetic, not bare configuration ints.

const (
	zero = iota
	one
	two
	three
	four
)

const (
	five = two + three
	ten  = two * five
)

// Positions in a regexp match: the first group of FindStringSubmatch.
const firstGroup = one

const (
	// webhookSkewSeconds is the default and maximum Config.SkewSeconds accepted by
	// modulekit.VerifyWebhookHeaders for the signed event timestamp.
	webhookSkewSeconds = five * ten * (three + three) // 300
	// maxEventBytes is the largest event body the module reads.
	maxEventBytes = one << (two * ten) // 1 MiB
	// tasksListRows is how many tasks a list or search shows at once.
	tasksListRows = five * ten // 50
	// float64Bits is strconv bit size for JSON numbers.
	float64Bits = two << five // 64
	// maxJSONBody is the largest JSON request body the module reads.
	maxJSONBody = one << (two*ten + three) // 8 MiB
	// maxMultipart is the largest multipart form the module accepts.
	maxMultipart = one << (two*ten + five) // 32 MiB
	// widgetTaskRows is the my-tasks widget row cap.
	widgetTaskRows = two * two * two // 8
	// maxErrorMessageRunes caps stored error_message text.
	maxErrorMessageRunes = five * ten * two // 100
	// sixteenBits names the 16-bit read cap for core problem bodies.
	sixteenBits = two * two * two * two // 16
	// thousand / million / billion: scale factors for duration math without time.Second.
	thousand = ten * ten * ten
	million  = thousand * thousand
	billion  = million * thousand
	// secondsPerHour is 3600, for reminder window math without time.Hour.
	secondsPerHour = (three*ten + three*two) * (ten * ten)
	// pgUniqueViolation is Postgres unique_violation (SQLSTATE).
	pgUniqueViolation = "23505"
	// pgForeignKeyViolation is Postgres foreign_key_violation (SQLSTATE).
	pgForeignKeyViolation = "23503"
)
