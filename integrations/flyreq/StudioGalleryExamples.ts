import type { PromptWithKey } from '@/lib/prompt-gallery-data';

const featured = [
  ['meadow', '治愈系插画', '角色', '用轻盈的笔触描绘一位迎风闭眼的短发女孩。白色连衣裙、雏菊草地和蓝天构成明亮的暖色画面，低视角取景。'],
  ['corgi', '可爱3D小狗', '角色', '制作一张柯基追逐黄球的三维动画剧照。镜头贴近草地，捕捉四爪腾空的瞬间，背景是柔软的积云。'],
  ['interior', '温馨家居场景', '场景', '以广角室内摄影呈现奶油色客厅。午后阳光透过大窗洒在棉麻沙发和浅木茶几上，两旁的绿植投下斑驳影子。'],
  ['boy', '少年插画', '角色', '画一位回头望向镜头的黑发少年，穿深色连帽衫。采用清透的动画上色，晴空下的远处城市轮廓略微虚化。'],
  ['castle', '梦幻城堡', '场景', '一座白石城堡立在云海之上，淡蓝和粉色的尖塔映着晨光。以横向远景表现童话世界的空间感。'],
  ['chibi', 'Q版女孩', '角色', '描绘捧着饮料的Q版女孩，圆脸、丸子头、黄色连帽衫。使用柔和的手绘线条，背景点缀小星星。'],
  ['sunset', '海边日落', '场景', '水平拍摄海边日落，太阳接近地平线。粉橙色天空倒映在海面，细小的浪花在前景卷起。'],
  ['bottle', '产品静物', '电商', '拍摄一只白色圆柱形护肤瓶，置于象牙白石台上。用侧光强调磨砂材质，白花和浅色背景保持虚焦。'],
] as const;

export const studioGalleryCategories = [...new Set(featured.map(item => item[2]))];

export const studioGalleryExamples: PromptWithKey[] = [
  ...featured.map(([id, title, category, content]) => ({
    id, uniqueKey: 'studio-' + id, title, category, content,
    images: ['/studio-preview/image-examples/gallery/' + id + '.webp'],
    tags: [category], contributor: 'MIDCODE Studio', source: 'MIDCODE Studio', notes: '',
  })),
  {
    id: 'forest-cabin', uniqueKey: 'studio-forest-cabin', title: '林间木屋',
    content: '从林间小径拍摄一座玻璃立面的木屋，松树环绕，午后的光穿过树冠洒在屋顶和石阶上。横向建筑摄影，保留木纹和玻璃反射。',
    images: ['/studio-preview/forest-cabin.webp'], tags: ['建筑', '自然光'],
    contributor: 'MIDCODE Studio', notes: '', source: 'MIDCODE Studio', category: '其他',
  },
  {
    id: 'alpine-sunset', uniqueKey: 'studio-alpine-sunset', title: '湖畔日落海报',
    content: '用横幅海报构图描绘日落时的山间湖泊。左侧低角度暖光照亮湖岸，右侧雪峰铺开冷色阴影，让平静的水面占据前景。',
    images: ['/studio-preview/image-examples/alpine-sunset.webp'], tags: ['风景', '日落'],
    contributor: 'MIDCODE Studio', notes: '', source: 'MIDCODE Studio', category: '海报',
  },
  {
    id: 'mountain-lake', uniqueKey: 'studio-mountain-lake', title: '雪山湖泊',
    content: '以自然旅行摄影风格表现高山湖泊，远处雪山在蓝天白云下延伸，近处岸线上的松树和野花倒映在清澈湖面。色彩清透，细节自然。',
    images: ['/studio-preview/image-examples/mountain-lake.webp'], tags: ['旅行', '摄影'],
    contributor: 'MIDCODE Studio', notes: '', source: 'MIDCODE Studio', category: '其他',
  },
];
