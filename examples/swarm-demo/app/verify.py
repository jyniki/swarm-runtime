from intervals import merge
import random
rnd=random.Random(1729)
for _ in range(100):
    data=[tuple(sorted(rnd.sample(range(-30,31),2))) for _ in range(rnd.randrange(16))]
    points={n for a,b in data for n in range(a,b)}
    want=list(zip(sorted(n for n in points if n-1 not in points),sorted(n+1 for n in points if n+1 not in points)))
    assert merge(iter(data))==want
print('100 cases passed')
