from double import double
from square import square
for x in range(-10,11):
 assert double(x)==x*2 and square(x)==x*x
print("42 checks passed")
