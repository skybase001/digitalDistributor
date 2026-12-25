export XY_TOKEN='你的闲鱼接口令牌'
export XY_ACCOUNT='你的XY_ACCOUNT'
export ITEM_ID='100001'
export ORDER_ID="TEST-$(date +%s)"

BODY=$(cat <<EOF
{
  "order_id": "$ORDER_ID",
  "shop_id": "$XY_ACCOUNT",
  "buyer_id": "test_buyer_001",
  "item_id": "$ITEM_ID",
  "quantity": "1"
}
EOF
)
