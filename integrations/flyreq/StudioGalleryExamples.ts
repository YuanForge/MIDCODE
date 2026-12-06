import type { PromptWithKey } from '@/lib/prompt-gallery-data';

export const studioGalleryExamples: PromptWithKey[] = [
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
