package model

type MarketListing struct {
	ID              int64  `xorm:"pk autoincr 'id'" json:"id"`
	UserID          int64  `xorm:"'user_id' index" json:"user_id"`
	Kind            string `xorm:"index varchar(12)" json:"kind"`
	Title           string `json:"title"`
	Body            string `xorm:"text" json:"body"`
	Contact         string `json:"contact"`
	Budget          int64  `json:"budget"`
	Status          string `xorm:"index" json:"status"`
	Revision        int64  `json:"revision"`
	Contractor      int64  `json:"contractor"`
	HeldReward      int64  `xorm:"notnull default(0)" json:"-"`
	RefundBy        int64  `xorm:"notnull default(0)" json:"refund_by"`
	ParticipantRole string `xorm:"-" json:"participant_role,omitempty"`
	Reason          string `json:"reason"`
}

func (*MarketListing) TableName() string { return "market_listings" }
