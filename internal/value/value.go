// Copyright (c) 2026 Karl Gaissmaier
// SPDX-License-Identifier: MIT

// Package value has the helpers for the payload type T of the tables.
//
// # T as type struct{} Detection
//
// IsEmptyStruct[T] reports whether T is `struct{}`. Such values carry no
// information: Table.Fprint leaves them out, and AggregatePersist doesn't
// compare them.
//
// # Value Equality
//
// [Equal] compares two values, for Table.Equal and AggregatePersist: with
// the method `Equal(T) bool` if T has it, otherwise with ==. The decision is
// made on the type T, as for Clone, not on the dynamic type of a value: for
// an interface type T, e.g. any, it is always ==.
//
// # Value Cloning
//
// If T has a method `Clone() T`, [CloneFnFactory] returns a function that
// calls it, and Table.Clone copies the values with it. Only Table.Clone
// does: persistent updates, transactions and Union never clone, the
// versions of a table share their values.
package value

// IsEmptyStruct reports whether type T is the unnamed empty struct type `struct{}`.
func IsEmptyStruct[T any]() bool {
	var zero T
	_, ok := any(zero).(struct{})
	return ok
}

// Equal compares two values of type T for equality.
//
// If T implements an `Equal(T) bool` method, its custom equality logic is used.
// Otherwise, values are compared directly using the == operator. Whether T
// implements it is decided on T itself, with its zero value, as in
// CloneFnFactory: for an interface type T, e.g. any, the zero value is nil
// and == is used, whatever the stored values implement. So the method
// can't change from value to value.
//
// If T is not comparable at runtime (such as a slice or map without an Equal
// method), a runtime panic will occur.
//
// Note: If T implements Equal(T) bool with a pointer receiver, the Equal
// method should handle nil receivers gracefully.
func Equal[T any](v1, v2 T) bool {
	var zero T
	if _, ok := any(zero).(interface{ Equal(T) bool }); ok {
		// T has the method, so has v1: the same concrete type
		return any(v1).(interface{ Equal(T) bool }).Equal(v2)
	}

	return any(v1) == any(v2)
}

// CloneFnFactory returns a function that takes a value of type T and returns
// a copy by calling its `Clone` method. It is used by Table.Clone.
//
// If T does not implement a `Clone() T` method, it returns nil.
//
// Note: If T implements `Clone() T` with a pointer receiver, the `Clone`
// method should handle nil receivers gracefully.
func CloneFnFactory[T any]() func(T) T {
	var zero T

	// Safely check if T implements the clone method using an inline interface.
	if _, ok := any(zero).(interface{ Clone() T }); ok {
		// Return an anonymous closure directly.
		// Since we already proved T implements the interface above,
		// the direct type assertion here is guaranteed to succeed.
		return func(val T) T {
			return any(val).(interface{ Clone() T }).Clone()
		}
	}

	return nil
}
