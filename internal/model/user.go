package model

import "time"

type User struct {
	SessionVersion  int64     `xorm:"notnull default(0) 'session_version'" json:"-"`
	Avatar          string    `xorm:"text 'avatar'" json:"-"`
	ID              int64     `xorm:"pk autoincr 'id'" json:"id"`
	Username        string    `xorm:"unique 'username'" json:"username"` // 注册用户名（唯一，可空留给老数据）
	Email           *string   `xorm:"unique 'email' null" json:"email"`  // 绑定邮箱（可空，用于找回密码）
	PasswordHash    string    `xorm:"notnull 'password_hash'" json:"-"`
	Role            string    `xorm:"notnull default('user') 'role'" json:"role"`
	Group           string    `xorm:"notnull default('') 'group'" json:"group"`                                // 用户分组，用于差异化定价（空=默认定价）
	VIPRechargeBase int64     `xorm:"notnull default(0) 'vip_recharge_baseline'" json:"vip_recharge_baseline"` // VIP 升档重新累计起点
	IsActive        bool      `xorm:"notnull default(true) 'is_active'" json:"is_active"`
	FrozenReason    string    `xorm:"notnull default('') 'frozen_reason'" json:"frozen_reason,omitempty"` // 冻结原因（解冻后清空）
	Balance         int64     `xorm:"notnull default(0) 'balance'" json:"balance"`
	RewardBalance   int64     `xorm:"notnull default(0) 'reward_balance'" json:"reward_balance"` // 可用余额中不可再次返佣的邀请奖励，含已授权额度
	RebateDebt      int64     `xorm:"notnull default(0) 'rebate_debt'" json:"rebate_debt"`       // 已转换奖励发生退款时，后续返佣先抵扣
	FrozenBalance   int64     `xorm:"notnull default(0) 'frozen_balance'" json:"frozen_balance"` // 冻结余额（邀请返佣所得）
	RebateRatio     *float64  `xorm:"'rebate_ratio' null" json:"rebate_ratio,omitempty"`         // 个人返佣比例（nil 时使用系统默认值）
	InviteCode      string    `xorm:"'invite_code'" json:"invite_code,omitempty"`                // 邀请码（唯一，注册时自动生成）
	InviterID       *int64    `xorm:"'inviter_id' null" json:"inviter_id,omitempty"`             // 邀请人 ID
	WechatQR        string    `xorm:"'wechat_qr'" json:"wechat_qr,omitempty"`                    // 微信二维码图片（客服专用）
	WechatOpenID    string    `xorm:"'wechat_openid'" json:"wechat_openid,omitempty"`            // 微信 OpenID（唯一）
	PaymentQRWechat string    `xorm:"'payment_qr_wechat'" json:"payment_qr_wechat,omitempty"`    // 用户微信收款码
	PaymentQRAlipay string    `xorm:"'payment_qr_alipay'" json:"payment_qr_alipay,omitempty"`    // 用户支付宝收款码
	CreatedAt       time.Time `xorm:"created 'created_at'" json:"created_at"`
	UpdatedAt       time.Time `xorm:"updated 'updated_at'" json:"updated_at"`
}

func (*User) TableName() string { return "users" }
